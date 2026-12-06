// The source of SoftHSM for the tests of the key store driver "pkcs11"
// (tests/keystores/pkcs11.sh). Fetched through the Go module proxy and
// checked against go.sum and the checksum database, so the tests always
// build exactly this source. SoftHSM 2.7 with ML-DSA (PKCS#11 3.2) has no
// release yet; Renovate keeps the version current.
module github.com/mtsonline/enterprisewiki/tests/keystores/softhsm

go 1.27

require github.com/softhsm/softhsmv2 v0.0.0-20261003141104-9ad87341c94f
