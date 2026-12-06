package keys

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/smallstep/pkcs7"
)

// Time stamps after RFC 3161 for the checkpoints of the key log (concept
// of the key management 4.7, decision K5: optional anchor outside the
// wiki). A time-stamping authority signs the digest of a checkpoint with
// the time it saw it; with the time stamp anybody can show later that the
// log was in that state at that time, without trusting the wiki.
//
// Only the digest leaves the wiki, never an entry. A time stamp counts only
// if its signature verifies, its signer may sign time stamps (extended key
// usage timeStamping) and chains up to the system certificates or the
// trust list "time-stamping authorities", it covers exactly the digest,
// and (when asked) it carries the nonce of the request.

var (
	oidSHA256        = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidTSTInfo       = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 1, 4}
	tsaTimeout       = 20 * time.Second
	tsaMaxAnswer     = 64 << 10
	errTSANotGranted = errors.New("tsa: the request was not granted")
)

type messageImprint struct {
	HashAlgorithm pkix.AlgorithmIdentifier
	HashedMessage []byte
}

type timeStampReq struct {
	Version        int
	MessageImprint messageImprint
	Nonce          *big.Int `asn1:"optional"`
	CertReq        bool     `asn1:"optional,default:false"`
}

type pkiStatusInfo struct {
	Status       int
	StatusString []asn1.RawValue `asn1:"optional"`
	FailInfo     asn1.BitString  `asn1:"optional"`
}

type timeStampResp struct {
	Status         pkiStatusInfo
	TimeStampToken asn1.RawValue `asn1:"optional"`
}

type accuracy struct {
	Seconds int `asn1:"optional"`
	Millis  int `asn1:"optional,tag:0"`
	Micros  int `asn1:"optional,tag:1"`
}

type tstInfo struct {
	Version        int
	Policy         asn1.ObjectIdentifier
	MessageImprint messageImprint
	SerialNumber   *big.Int
	GenTime        time.Time     `asn1:"generalized"`
	Accuracy       accuracy      `asn1:"optional"`
	Ordering       bool          `asn1:"optional,default:false"`
	Nonce          *big.Int      `asn1:"optional"`
	TSA            asn1.RawValue `asn1:"optional,explicit,tag:0"`
	Extensions     asn1.RawValue `asn1:"optional,tag:1"`
}

// TimeStamp is a checked time stamp.
type TimeStamp struct {
	Token   []byte    // the token (CMS SignedData) as the authority sent it
	GenTime time.Time // the time the authority states
	Signer  string    // the subject of the authority's certificate
}

// RequestTimeStamp asks the authority at tsaURL for a time stamp of digest
// (SHA-256) and checks the answer. client sends the request (its transport
// checks the server); pool is what the authority's certificate must chain
// up to.
func RequestTimeStamp(ctx context.Context, client *http.Client, tsaURL string, digest []byte, pool *x509.CertPool) (*TimeStamp, error) {
	u, err := url.Parse(tsaURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, errors.New("tsa: the address must be an http(s) address")
	}
	if len(digest) != sha256.Size {
		return nil, errors.New("tsa: a SHA-256 digest is needed")
	}
	nonce, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
	if err != nil {
		return nil, err
	}
	req, err := asn1.Marshal(timeStampReq{Version: 1, MessageImprint: messageImprint{
		HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256, Parameters: asn1.NullRawValue}, HashedMessage: digest},
		Nonce: nonce, CertReq: true})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, tsaTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(req))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/timestamp-query")
	res, err := client.Do(hreq) // #nosec G704 -- the address of the authority an administrator set
	if err != nil {
		return nil, fmt.Errorf("tsa: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, int64(tsaMaxAnswer)+1))
	if err != nil {
		return nil, fmt.Errorf("tsa: %w", err)
	}
	if res.StatusCode != http.StatusOK || len(raw) > tsaMaxAnswer {
		return nil, fmt.Errorf("tsa: answer %d (%d bytes)", res.StatusCode, len(raw))
	}
	var resp timeStampResp
	if rest, err := asn1.Unmarshal(raw, &resp); err != nil || len(rest) != 0 {
		return nil, fmt.Errorf("tsa: not a time-stamp answer: %v", err)
	}
	if resp.Status.Status != 0 && resp.Status.Status != 1 { // granted, granted with modifications
		return nil, fmt.Errorf("%w (status %d)", errTSANotGranted, resp.Status.Status)
	}
	if len(resp.TimeStampToken.FullBytes) == 0 {
		return nil, errors.New("tsa: the answer holds no time stamp")
	}
	return VerifyTimeStamp(resp.TimeStampToken.FullBytes, digest, nonce, pool)
}

// VerifyTimeStamp checks a token: signature, signer allowed to sign time
// stamps and chaining up to pool at the stated time, digest (and nonce if
// given).
func VerifyTimeStamp(token, digest []byte, nonce *big.Int, pool *x509.CertPool) (*TimeStamp, error) {
	p7, err := pkcs7.Parse(token)
	if err != nil {
		return nil, fmt.Errorf("tsa: %w", err)
	}
	var info tstInfo
	if rest, err := asn1.Unmarshal(p7.Content, &info); err != nil || len(rest) != 0 {
		return nil, fmt.Errorf("tsa: no time-stamp information: %v", err)
	}
	if !info.MessageImprint.HashAlgorithm.Algorithm.Equal(oidSHA256) || !bytes.Equal(info.MessageImprint.HashedMessage, digest) {
		return nil, errors.New("tsa: the time stamp covers another digest")
	}
	if nonce != nil && (info.Nonce == nil || info.Nonce.Cmp(nonce) != 0) {
		return nil, errors.New("tsa: the time stamp answers another request")
	}
	signer := p7.GetOnlySigner()
	if signer == nil {
		return nil, errors.New("tsa: no single signer")
	}
	if !slices.Contains(signer.ExtKeyUsage, x509.ExtKeyUsageTimeStamping) {
		return nil, errors.New("tsa: the signer may not sign time stamps")
	}
	if err := p7.VerifyWithChainAtTime(pool, info.GenTime); err != nil {
		return nil, fmt.Errorf("tsa: %w", err)
	}
	if !isTSTInfo(token) {
		return nil, errors.New("tsa: the token holds no time-stamp information")
	}
	return &TimeStamp{Token: token, GenTime: info.GenTime, Signer: signer.Subject.String()}, nil
}

// isTSTInfo reports whether the signed content of token is of the type
// id-ct-TSTInfo (the signature covers the type too).
func isTSTInfo(token []byte) bool {
	var ci struct {
		Type    asn1.ObjectIdentifier
		Content struct {
			Version          int
			DigestAlgorithms asn1.RawValue
			Encap            struct {
				Type    asn1.ObjectIdentifier
				Content asn1.RawValue `asn1:"optional,explicit,tag:0"`
			}
			Rest asn1.RawValue `asn1:"optional"`
		} `asn1:"explicit,tag:0"`
	}
	if _, err := asn1.UnmarshalWithParams(token, &ci, ""); err != nil {
		return false
	}
	return ci.Content.Encap.Type.Equal(oidTSTInfo)
}

// CheckpointDigest is what leaves the wiki to anchor a checkpoint: the
// SHA-256 digest a time stamp or an OpenTimestamps proof covers.
func CheckpointDigest(seq int64, hash []byte) []byte {
	sum := crypto.SHA256.New()
	sum.Write(checkpointMessage(seq, hash))
	return sum.Sum(nil)
}
