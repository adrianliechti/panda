package browser

// The hybrid KEMs of draft-irtf-cfrg-concrete-hybrid-kems: ML-KEM combined
// with an elliptic-curve Diffie-Hellman, in the hybrid-kems draft's CG
// framework (MLKEM768-X25519 is X-Wing). A private key is a 32-byte seed,
// expanded with SHAKE256 into the ML-KEM seed and the group's seed.

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha3"
)

type hybridKEM struct {
	pq     *mlkemParams
	curve  ecdh.Curve
	seedT  int // bytes of the group's seed
	scalar int // bytes of a scalar (one RandomScalar attempt)
	elem   int // bytes of an encoded group element
	label  []byte
}

var hybridKEMs = map[string]*hybridKEM{
	"MLKEM768-P256":   {mlkemSets["ML-KEM-768"], ecdh.P256(), 128, 32, 65, []byte("MLKEM768-P256")},
	"MLKEM768-X25519": {mlkemSets["ML-KEM-768"], ecdh.X25519(), 32, 32, 32, []byte(`\.//^\`)},
	"MLKEM1024-P384":  {mlkemSets["ML-KEM-1024"], ecdh.P384(), 48, 48, 97, []byte("MLKEM1024-P384")},
}

func init() {
	for name, h := range hybridKEMs {
		pqSchemes[name] = &pqScheme{
			name: name, seedSize: 32,
			expand:   h.expand,
			checkPub: h.checkPub,
			encaps:   h.encaps,
			decaps:   h.decaps,
		}
	}
}

// randomScalar is the group's RandomScalar: the first chunk of the seed that
// is a valid (non-zero, reduced) scalar; X25519 takes the seed as it is.
func (h *hybridKEM) randomScalar(seed []byte) (*ecdh.PrivateKey, bool) {
	for o := 0; o+h.scalar <= len(seed); o += h.scalar {
		if k, err := h.curve.NewPrivateKey(seed[o : o+h.scalar]); err == nil {
			return k, true
		}
	}
	return nil, false
}

// split returns the ML-KEM seed and the group's private key of a seed.
func (h *hybridKEM) split(seed []byte) ([]byte, *ecdh.PrivateKey, bool) {
	full := make([]byte, 64+h.seedT)
	x := sha3.NewSHAKE256()
	x.Write(seed)
	x.Read(full)
	k, ok := h.randomScalar(full[64:])
	return full[:64], k, ok
}

// expand gives the encapsulation key ek_PQ‖ek_T and, as the private key,
// the ML-KEM decapsulation key followed by the group's scalar.
func (h *hybridKEM) expand(seed []byte) (pub, priv []byte) {
	pqSeed, kt, ok := h.split(seed)
	if !ok {
		return nil, nil
	}
	ek, dk := h.pq.keyGen(pqSeed)
	return append(ek, kt.PublicKey().Bytes()...), append(dk, kt.Bytes()...)
}

func (h *hybridKEM) checkPub(pub []byte) bool {
	n := h.pq.ekSize
	if len(pub) != n+h.elem || !h.pq.checkEK(pub[:n]) {
		return false
	}
	_, err := h.curve.NewPublicKey(pub[n:])
	return err == nil
}

func (h *hybridKEM) combine(ssPQ, ssT, ctT, ekT []byte) []byte {
	d := sha3.New256()
	for _, b := range [][]byte{ssPQ, ssT, ctT, ekT, h.label} {
		d.Write(b)
	}
	return d.Sum(nil)
}

func (h *hybridKEM) encaps(pub []byte) ([]byte, []byte, bool) {
	ekPQ, ekT := pub[:h.pq.ekSize], pub[h.pq.ekSize:]
	peer, err := h.curve.NewPublicKey(ekT)
	if err != nil {
		return nil, nil, false
	}
	ssPQ, ctPQ := h.pq.encaps(ekPQ, nil)
	seed := make([]byte, h.seedT)
	var eph *ecdh.PrivateKey
	for ok := false; !ok; {
		_, _ = rand.Read(seed)
		eph, ok = h.randomScalar(seed)
	}
	ssT, err := eph.ECDH(peer)
	if err != nil {
		return nil, nil, false
	}
	ctT := eph.PublicKey().Bytes()
	return h.combine(ssPQ, ssT, ctT, ekT), append(ctPQ, ctT...), true
}

func (h *hybridKEM) decaps(priv, ct []byte) ([]byte, bool) {
	if len(ct) != h.pq.ctSize+h.elem {
		return nil, false
	}
	dk, scalar := priv[:h.pq.dkSize], priv[h.pq.dkSize:]
	ctPQ, ctT := ct[:h.pq.ctSize], ct[h.pq.ctSize:]
	kt, err := h.curve.NewPrivateKey(scalar)
	if err != nil {
		return nil, false
	}
	peer, err := h.curve.NewPublicKey(ctT)
	if err != nil {
		return nil, false
	}
	ssT, err := kt.ECDH(peer)
	if err != nil {
		return nil, false
	}
	ssPQ := h.pq.decaps(dk, ctPQ)
	return h.combine(ssPQ, ssT, ctT, kt.PublicKey().Bytes()), true
}
