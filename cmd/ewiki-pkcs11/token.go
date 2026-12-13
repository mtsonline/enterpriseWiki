//go:build cgo && linux

package main

/*
#cgo CFLAGS: -I${SRCDIR}/include -O2 -Wall
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>
#include <string.h>
#include "pkcs11.h"

// The module is reached only through its function list; these helpers
// call through it, because cgo cannot call C function pointers.

static CK_FUNCTION_LIST_PTR p11;

static CK_RV p11_load(const char *path, void **handle) {
	*handle = dlopen(path, RTLD_NOW | RTLD_LOCAL);
	if (*handle == NULL) return CKR_GENERAL_ERROR;
	CK_C_GetFunctionList get = (CK_C_GetFunctionList)dlsym(*handle, "C_GetFunctionList");
	if (get == NULL) return CKR_GENERAL_ERROR;
	CK_RV rv = get(&p11);
	if (rv != CKR_OK) return rv;
	CK_C_INITIALIZE_ARGS args;
	memset(&args, 0, sizeof(args));
	args.flags = CKF_OS_LOCKING_OK;
	return p11->C_Initialize(&args);
}

static CK_RV p11_info(CK_INFO *info) { return p11->C_GetInfo(info); }

static CK_RV p11_slots(CK_SLOT_ID *slots, CK_ULONG *n) { return p11->C_GetSlotList(CK_TRUE, slots, n); }

static CK_RV p11_token(CK_SLOT_ID slot, CK_TOKEN_INFO *info) { return p11->C_GetTokenInfo(slot, info); }

static CK_RV p11_mechanisms(CK_SLOT_ID slot, CK_MECHANISM_TYPE *list, CK_ULONG *n) {
	return p11->C_GetMechanismList(slot, list, n);
}

static CK_RV p11_open(CK_SLOT_ID slot, CK_SESSION_HANDLE *s) {
	return p11->C_OpenSession(slot, CKF_SERIAL_SESSION | CKF_RW_SESSION, NULL, NULL, s);
}

static CK_RV p11_login(CK_SESSION_HANDLE s, unsigned char *pin, CK_ULONG n) {
	CK_RV rv = p11->C_Login(s, CKU_USER, pin, n);
	return rv == CKR_USER_ALREADY_LOGGED_IN ? CKR_OK : rv;
}

static CK_RV p11_close(CK_SESSION_HANDLE s) { return p11->C_CloseSession(s); }

// p11_find returns the number of objects of class cls with label (up to 2,
// so a duplicate shows) and the first one.
static CK_RV p11_find(CK_SESSION_HANDLE s, CK_OBJECT_CLASS cls, char *label, CK_ULONG labelLen,
		CK_OBJECT_HANDLE *obj, CK_ULONG *count) {
	CK_ATTRIBUTE tpl[] = {
		{CKA_CLASS, &cls, sizeof(cls)},
		{CKA_LABEL, label, labelLen},
	};
	CK_RV rv = p11->C_FindObjectsInit(s, tpl, 2);
	if (rv != CKR_OK) return rv;
	CK_OBJECT_HANDLE found[2];
	rv = p11->C_FindObjects(s, found, 2, count);
	p11->C_FindObjectsFinal(s);
	if (rv == CKR_OK && *count > 0) *obj = found[0];
	return rv;
}

// p11_generate makes a key pair that never leaves the token: sensitive,
// not extractable, kept on the token. kind 0: Ed25519, 1: ML-DSA-65.
static CK_RV p11_generate(CK_SESSION_HANDLE s, int kind, char *label, CK_ULONG labelLen,
		CK_OBJECT_HANDLE *pub, CK_OBJECT_HANDLE *priv) {
	CK_BBOOL yes = CK_TRUE, no = CK_FALSE;
	// OID 1.3.101.112 (Ed25519)
	CK_BYTE ed25519Oid[] = {0x06, 0x03, 0x2B, 0x65, 0x70};
	CK_ML_DSA_PARAMETER_SET_TYPE set = CKP_ML_DSA_65;
	CK_MECHANISM mech = {kind == 0 ? CKM_EC_EDWARDS_KEY_PAIR_GEN : CKM_ML_DSA_KEY_PAIR_GEN, NULL, 0};
	CK_ATTRIBUTE pubTpl[] = {
		{CKA_TOKEN, &yes, sizeof(yes)},
		{CKA_VERIFY, &yes, sizeof(yes)},
		{CKA_LABEL, label, labelLen},
		{CKA_ID, label, labelLen},
		{kind == 0 ? CKA_EC_PARAMS : CKA_PARAMETER_SET,
			kind == 0 ? (void *)ed25519Oid : (void *)&set,
			kind == 0 ? sizeof(ed25519Oid) : sizeof(set)},
	};
	CK_ATTRIBUTE privTpl[] = {
		{CKA_TOKEN, &yes, sizeof(yes)},
		{CKA_PRIVATE, &yes, sizeof(yes)},
		{CKA_SENSITIVE, &yes, sizeof(yes)},
		{CKA_EXTRACTABLE, &no, sizeof(no)},
		{CKA_SIGN, &yes, sizeof(yes)},
		{CKA_LABEL, label, labelLen},
		{CKA_ID, label, labelLen},
	};
	return p11->C_GenerateKeyPair(s, &mech, pubTpl, 5, privTpl, 7, pub, priv);
}

// p11_attr reads one attribute into buf (len in, length out).
static CK_RV p11_attr(CK_SESSION_HANDLE s, CK_OBJECT_HANDLE obj, CK_ATTRIBUTE_TYPE type,
		unsigned char *buf, CK_ULONG *len) {
	CK_ATTRIBUTE a = {type, buf, *len};
	CK_RV rv = p11->C_GetAttributeValue(s, obj, &a, 1);
	*len = a.ulValueLen;
	return rv;
}

// p11_sign signs with obj. kind 0: Ed25519 (pure), 1: ML-DSA-65 (pure),
// with the context string if ctxLen > 0 (CK_SIGN_ADDITIONAL_CONTEXT).
static CK_RV p11_sign(CK_SESSION_HANDLE s, CK_OBJECT_HANDLE obj, int kind,
		unsigned char *data, CK_ULONG dataLen, unsigned char *ctx, CK_ULONG ctxLen,
		unsigned char *sig, CK_ULONG *sigLen) {
	CK_SIGN_ADDITIONAL_CONTEXT param;
	CK_MECHANISM mech = {kind == 0 ? CKM_EDDSA : CKM_ML_DSA, NULL, 0};
	if (kind == 1 && ctxLen > 0) {
		param.hedgeVariant = CKH_HEDGE_PREFERRED;
		param.pContext = ctx;
		param.ulContextLen = ctxLen;
		mech.pParameter = &param;
		mech.ulParameterLen = sizeof(param);
	}
	CK_RV rv = p11->C_SignInit(s, &mech, obj);
	if (rv != CKR_OK) return rv;
	return p11->C_Sign(s, data, dataLen, sig, sigLen);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"unsafe"

	"github.com/mtsonline/enterprisewiki/internal/keys/p11proto"
)

// token is the one token the helper uses, with one session that is
// logged in. Calls are serialised: a token is not faster in parallel, and
// one session is simplest to keep right.
type token struct {
	mu      sync.Mutex
	slot    C.CK_SLOT_ID
	session C.CK_SESSION_HANDLE
	info    p11proto.Info
}

func rvError(op string, rv C.CK_RV) error {
	return fmt.Errorf("%s: CKR 0x%x", op, uint64(rv))
}

// openToken loads the module, finds the token by its label and logs in.
func openToken(module, label string, pin []byte) (*token, error) {
	cmod := C.CString(module)
	defer C.free(unsafe.Pointer(cmod))
	var handle unsafe.Pointer
	if rv := C.p11_load(cmod, &handle); rv != C.CKR_OK {
		return nil, rvError("loading the module", rv)
	}
	var ci C.CK_INFO
	if rv := C.p11_info(&ci); rv != C.CKR_OK {
		return nil, rvError("C_GetInfo", rv)
	}
	var n C.CK_ULONG
	if rv := C.p11_slots(nil, &n); rv != C.CKR_OK {
		return nil, rvError("C_GetSlotList", rv)
	}
	if n == 0 {
		return nil, errors.New("no token present")
	}
	slots := make([]C.CK_SLOT_ID, n)
	if rv := C.p11_slots(&slots[0], &n); rv != C.CKR_OK {
		return nil, rvError("C_GetSlotList", rv)
	}
	t := &token{}
	found := false
	for _, s := range slots[:n] {
		var ti C.CK_TOKEN_INFO
		if C.p11_token(s, &ti) != C.CKR_OK {
			continue
		}
		if trimPadded(C.GoBytes(unsafe.Pointer(&ti.label[0]), 32)) == label {
			if found {
				return nil, fmt.Errorf("two tokens are labelled %q", label)
			}
			t.slot, found = s, true
		}
	}
	if !found {
		return nil, fmt.Errorf("no token labelled %q", label)
	}
	t.info = p11proto.Info{
		Cryptoki: strconv.Itoa(int(ci.cryptokiVersion.major)) + "." + strconv.Itoa(int(ci.cryptokiVersion.minor)),
		Token:    label,
	}
	var m C.CK_ULONG
	if rv := C.p11_mechanisms(t.slot, nil, &m); rv != C.CKR_OK {
		return nil, rvError("C_GetMechanismList", rv)
	}
	if m > 0 {
		mechs := make([]C.CK_MECHANISM_TYPE, m)
		if rv := C.p11_mechanisms(t.slot, &mechs[0], &m); rv != C.CKR_OK {
			return nil, rvError("C_GetMechanismList", rv)
		}
		for _, x := range mechs[:m] {
			switch x {
			case C.CKM_ML_DSA:
				t.info.MLDSA = true
			case C.CKM_EDDSA:
				t.info.EdDSA = true
			}
		}
	}
	// the context string of ML-DSA is part of PKCS#11 3.2; the wiki checks
	// every signature, so a module that ignored it would be noticed
	t.info.MLDSAContext = t.info.MLDSA && (ci.cryptokiVersion.major > 3 || (ci.cryptokiVersion.major == 3 && ci.cryptokiVersion.minor >= 2))
	if err := t.login(pin); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *token) login(pin []byte) error {
	if rv := C.p11_open(t.slot, &t.session); rv != C.CKR_OK {
		return rvError("C_OpenSession", rv)
	}
	if len(pin) == 0 {
		return errors.New("empty PIN")
	}
	cpin := C.CBytes(pin)
	defer func() {
		C.memset(cpin, 0, C.size_t(len(pin)))
		C.free(cpin)
	}()
	if rv := C.p11_login(t.session, (*C.uchar)(cpin), C.CK_ULONG(len(pin))); rv != C.CKR_OK {
		_ = C.p11_close(t.session)
		return rvError("C_Login", rv)
	}
	return nil
}

func partLabel(label, part string) string {
	if part == p11proto.PartEd25519 {
		return label + "-ed25519"
	}
	return label + "-mldsa65"
}

// find returns the one object of class cls labelled label.
func (t *token) find(cls C.CK_OBJECT_CLASS, label string) (C.CK_OBJECT_HANDLE, int, error) {
	cl := C.CString(label)
	defer C.free(unsafe.Pointer(cl))
	var obj C.CK_OBJECT_HANDLE
	var count C.CK_ULONG
	if rv := C.p11_find(t.session, cls, cl, C.CK_ULONG(len(label)), &obj, &count); rv != C.CKR_OK {
		return 0, 0, rvError("C_FindObjects", rv)
	}
	return obj, int(count), nil
}

// generate makes both key pairs of a new key labelled label and returns
// their public keys. A label in use is refused.
func (t *token) generate(label string) (ed, ml []byte, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, part := range []string{p11proto.PartEd25519, p11proto.PartMLDSA} {
		for _, cls := range []C.CK_OBJECT_CLASS{C.CKO_PUBLIC_KEY, C.CKO_PRIVATE_KEY} {
			if _, n, err := t.find(cls, partLabel(label, part)); err != nil {
				return nil, nil, err
			} else if n > 0 {
				return nil, nil, fmt.Errorf("a key labelled %q exists", label)
			}
		}
	}
	for kind, part := range []string{p11proto.PartEd25519, p11proto.PartMLDSA} {
		pl := partLabel(label, part)
		cl := C.CString(pl)
		var pub, priv C.CK_OBJECT_HANDLE
		rv := C.p11_generate(t.session, C.int(kind), cl, C.CK_ULONG(len(pl)), &pub, &priv)
		C.free(unsafe.Pointer(cl))
		if rv != C.CKR_OK {
			return nil, nil, rvError("C_GenerateKeyPair "+part, rv)
		}
		attr := C.CK_ATTRIBUTE_TYPE(C.CKA_VALUE)
		if kind == 0 {
			attr = C.CKA_EC_POINT
		}
		buf := make([]byte, 4096)
		n := C.CK_ULONG(len(buf))
		if rv := C.p11_attr(t.session, pub, attr, (*C.uchar)(unsafe.Pointer(&buf[0])), &n); rv != C.CKR_OK {
			return nil, nil, rvError("C_GetAttributeValue "+part, rv)
		}
		val := append([]byte{}, buf[:n]...)
		if kind == 0 {
			ed = ecPoint(val)
		} else {
			ml = val
		}
	}
	return ed, ml, nil
}

// ecPoint returns the 32 bytes of an Ed25519 key from CKA_EC_POINT, which
// modules give raw or as a DER OCTET STRING.
func ecPoint(v []byte) []byte {
	if len(v) == 34 && v[0] == 0x04 && v[1] == 32 {
		return v[2:]
	}
	return v
}

// sign signs data with one part of the key labelled label.
func (t *token) sign(label, part string, data []byte, context string) ([]byte, error) {
	if part != p11proto.PartEd25519 && part != p11proto.PartMLDSA {
		return nil, errors.New("unknown part")
	}
	if part == p11proto.PartEd25519 && context != "" {
		return nil, errors.New("Ed25519 takes no context")
	}
	if len(context) > 255 || len(data) == 0 {
		return nil, errors.New("bad data or context")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	obj, n, err := t.find(C.CKO_PRIVATE_KEY, partLabel(label, part))
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, fmt.Errorf("%d keys labelled %q", n, label)
	}
	kind := 0
	if part == p11proto.PartMLDSA {
		kind = 1
	}
	cdata := C.CBytes(data)
	defer C.free(cdata)
	var cctx unsafe.Pointer
	if context != "" {
		cctx = C.CBytes([]byte(context))
		defer C.free(cctx)
	}
	sig := make([]byte, 8192)
	sl := C.CK_ULONG(len(sig))
	if rv := C.p11_sign(t.session, obj, C.int(kind), (*C.uchar)(cdata), C.CK_ULONG(len(data)),
		(*C.uchar)(cctx), C.CK_ULONG(len(context)), (*C.uchar)(unsafe.Pointer(&sig[0])), &sl); rv != C.CKR_OK {
		return nil, rvError("C_Sign "+part, rv)
	}
	return append([]byte{}, sig[:sl]...), nil
}

// trimPadded trims the blanks PKCS#11 pads labels with.
func trimPadded(b []byte) string {
	end := len(b)
	for end > 0 && (b[end-1] == ' ' || b[end-1] == 0) {
		end--
	}
	return string(b[:end])
}
