package browser

// ML-KEM (FIPS 203) for its three parameter sets. The standard library's
// crypto/mlkem lacks ML-KEM-512, so the scheme is implemented here once, for
// all three; the tests check it against the library for the other two.

import (
	"crypto/rand"
	"crypto/sha3"
	"crypto/subtle"
)

const (
	mlq = 3329
	mln = 256
)

type mlkemParams struct {
	name                   string
	k, eta1, du, dv        int
	ekSize, dkSize, ctSize int
}

func newMlkemParams(name string, k, eta1, du, dv int) *mlkemParams {
	return &mlkemParams{name, k, eta1, du, dv, 384*k + 32, 768*k + 96, 32 * (du*k + dv)}
}

var mlkemSets = map[string]*mlkemParams{
	"ML-KEM-512":  newMlkemParams("ML-KEM-512", 2, 3, 10, 4),
	"ML-KEM-768":  newMlkemParams("ML-KEM-768", 3, 2, 10, 4),
	"ML-KEM-1024": newMlkemParams("ML-KEM-1024", 4, 2, 11, 5),
}

type mlPoly [mln]uint32 // coefficients in [0, q)

// mlZetas[i] is 17^BitRev7(i) and mlGammas[i] 17^(2·BitRev7(i)+1), mod q.
var mlZetas, mlGammas [128]uint32

func init() {
	pow := func(e int) uint32 {
		r := uint32(1)
		for ; e > 0; e-- {
			r = r * 17 % mlq
		}
		return r
	}
	for i := 0; i < 128; i++ {
		br := 0
		for b := 0; b < 7; b++ {
			br |= (i >> b & 1) << (6 - b)
		}
		mlZetas[i] = pow(br)
		mlGammas[i] = pow(2*br + 1)
	}
}

func mlAdd(a, b uint32) uint32 { return (a + b) % mlq }
func mlSub(a, b uint32) uint32 { return (a + mlq - b) % mlq }
func mlMul(a, b uint32) uint32 { return a * b % mlq }

// ntt is FIPS 203 Algorithm 9, in place.
func (f *mlPoly) ntt() {
	i := 1
	for l := 128; l >= 2; l /= 2 {
		for start := 0; start < mln; start += 2 * l {
			z := mlZetas[i]
			i++
			for j := start; j < start+l; j++ {
				t := mlMul(z, f[j+l])
				f[j+l] = mlSub(f[j], t)
				f[j] = mlAdd(f[j], t)
			}
		}
	}
}

// invNTT is FIPS 203 Algorithm 10, in place.
func (f *mlPoly) invNTT() {
	i := 127
	for l := 2; l <= 128; l *= 2 {
		for start := 0; start < mln; start += 2 * l {
			z := mlZetas[i]
			i--
			for j := start; j < start+l; j++ {
				t := f[j]
				f[j] = mlAdd(t, f[j+l])
				f[j+l] = mlMul(z, mlSub(f[j+l], t))
			}
		}
	}
	for j := range f {
		f[j] = mlMul(f[j], 3303)
	}
}

// mulAdd adds f∘g (FIPS 203 Algorithm 11) to acc.
func (acc *mlPoly) mulAdd(f, g *mlPoly) {
	for i := 0; i < 128; i++ {
		a0, a1, b0, b1 := f[2*i], f[2*i+1], g[2*i], g[2*i+1]
		c0 := mlAdd(mlMul(a0, b0), mlMul(mlMul(a1, b1), mlGammas[i]))
		c1 := mlAdd(mlMul(a0, b1), mlMul(a1, b0))
		acc[2*i] = mlAdd(acc[2*i], c0)
		acc[2*i+1] = mlAdd(acc[2*i+1], c1)
	}
}

func (f *mlPoly) add(g *mlPoly) {
	for i := range f {
		f[i] = mlAdd(f[i], g[i])
	}
}

// sampleNTT is FIPS 203 Algorithm 7 on ρ‖j‖i.
func sampleNTT(rho []byte, j, i byte) mlPoly {
	h := sha3.NewSHAKE128()
	h.Write(rho)
	h.Write([]byte{j, i})
	var a mlPoly
	var c [168]byte
	n := 0
	for n < mln {
		h.Read(c[:])
		for o := 0; o+3 <= len(c) && n < mln; o += 3 {
			d1 := uint32(c[o]) | uint32(c[o+1]&15)<<8
			d2 := uint32(c[o+1])>>4 | uint32(c[o+2])<<4
			if d1 < mlq {
				a[n] = d1
				n++
			}
			if d2 < mlq && n < mln {
				a[n] = d2
				n++
			}
		}
	}
	return a
}

// samplePolyCBD is FIPS 203 Algorithm 8 on PRF_η(s, b).
func samplePolyCBD(eta int, s []byte, b byte) mlPoly {
	h := sha3.NewSHAKE256()
	h.Write(s)
	h.Write([]byte{b})
	buf := make([]byte, 64*eta)
	h.Read(buf)
	bit := func(k int) uint32 { return uint32(buf[k/8] >> (k % 8) & 1) }
	var f mlPoly
	for i := 0; i < mln; i++ {
		var x, y uint32
		for j := 0; j < eta; j++ {
			x += bit(2*i*eta + j)
			y += bit(2*i*eta + eta + j)
		}
		f[i] = mlSub(x, y)
	}
	return f
}

// byteEncode is FIPS 203 Algorithm 5.
func byteEncode(f *mlPoly, d int, out []byte) []byte {
	var acc uint64
	bits := 0
	for _, a := range f {
		acc |= uint64(a) << bits
		bits += d
		for bits >= 8 {
			out = append(out, byte(acc))
			acc >>= 8
			bits -= 8
		}
	}
	return out
}

// byteDecode is FIPS 203 Algorithm 6; ok is false when d is 12 and a
// coefficient is not below q.
func byteDecode(b []byte, d int) (f mlPoly, ok bool) {
	ok = true
	var acc uint64
	bits, o := 0, 0
	mask := uint64(1)<<d - 1
	for i := range f {
		for bits < d {
			acc |= uint64(b[o]) << bits
			o++
			bits += 8
		}
		v := uint32(acc & mask)
		acc >>= d
		bits -= d
		if d == 12 && v >= mlq {
			ok = false
			v %= mlq
		}
		f[i] = v
	}
	return f, ok
}

func compress(f *mlPoly, d int) {
	for i, x := range f {
		f[i] = ((x<<d + mlq/2) / mlq) & (1<<d - 1)
	}
}

func decompress(f *mlPoly, d int) {
	for i, y := range f {
		f[i] = (y*mlq + 1<<(d-1)) >> d
	}
}

func mlG(parts ...[]byte) ([]byte, []byte) {
	h := sha3.New512()
	for _, p := range parts {
		h.Write(p)
	}
	s := h.Sum(nil)
	return s[:32], s[32:]
}

func mlH(b []byte) []byte {
	s := sha3.Sum256(b)
	return s[:]
}

func mlJ(parts ...[]byte) []byte {
	h := sha3.NewSHAKE256()
	for _, p := range parts {
		h.Write(p)
	}
	out := make([]byte, 32)
	h.Read(out)
	return out
}

// pkeKeyGen is K-PKE.KeyGen (FIPS 203 Algorithm 13).
func (p *mlkemParams) pkeKeyGen(d []byte) (ek, dk []byte) {
	rho, sigma := mlG(d, []byte{byte(p.k)})
	k := p.k
	s := make([]mlPoly, k)
	e := make([]mlPoly, k)
	n := byte(0)
	for i := range s {
		s[i] = samplePolyCBD(p.eta1, sigma, n)
		n++
	}
	for i := range e {
		e[i] = samplePolyCBD(p.eta1, sigma, n)
		n++
	}
	for i := range s {
		s[i].ntt()
		e[i].ntt()
	}
	for i := 0; i < k; i++ {
		t := e[i]
		for j := 0; j < k; j++ {
			a := sampleNTT(rho, byte(j), byte(i))
			t.mulAdd(&a, &s[j])
		}
		ek = byteEncode(&t, 12, ek)
	}
	ek = append(ek, rho...)
	for i := range s {
		dk = byteEncode(&s[i], 12, dk)
	}
	return ek, dk
}

// pkeEncrypt is K-PKE.Encrypt (FIPS 203 Algorithm 14).
func (p *mlkemParams) pkeEncrypt(ek, m, r []byte) []byte {
	k := p.k
	t := make([]mlPoly, k)
	for i := range t {
		t[i], _ = byteDecode(ek[384*i:], 12)
	}
	rho := ek[384*k:]
	y := make([]mlPoly, k)
	e1 := make([]mlPoly, k)
	n := byte(0)
	for i := range y {
		y[i] = samplePolyCBD(p.eta1, r, n)
		n++
	}
	for i := range e1 {
		e1[i] = samplePolyCBD(2, r, n)
		n++
	}
	e2 := samplePolyCBD(2, r, n)
	for i := range y {
		y[i].ntt()
	}
	var c []byte
	for i := 0; i < k; i++ {
		var u mlPoly
		for j := 0; j < k; j++ {
			a := sampleNTT(rho, byte(i), byte(j)) // Â[j][i]: the transpose
			u.mulAdd(&a, &y[j])
		}
		u.invNTT()
		u.add(&e1[i])
		compress(&u, p.du)
		c = byteEncode(&u, p.du, c)
	}
	mu, _ := byteDecode(m, 1)
	decompress(&mu, 1)
	var v mlPoly
	for i := 0; i < k; i++ {
		v.mulAdd(&t[i], &y[i])
	}
	v.invNTT()
	v.add(&e2)
	v.add(&mu)
	compress(&v, p.dv)
	return byteEncode(&v, p.dv, c)
}

// pkeDecrypt is K-PKE.Decrypt (FIPS 203 Algorithm 15).
func (p *mlkemParams) pkeDecrypt(dk, c []byte) []byte {
	k := p.k
	var w mlPoly
	for i := 0; i < k; i++ {
		u, _ := byteDecode(c[32*p.du*i:], p.du)
		decompress(&u, p.du)
		u.ntt()
		s, _ := byteDecode(dk[384*i:], 12)
		w.mulAdd(&s, &u)
	}
	w.invNTT()
	v, _ := byteDecode(c[32*p.du*k:], p.dv)
	decompress(&v, p.dv)
	for i := range v {
		v[i] = mlSub(v[i], w[i])
	}
	compress(&v, 1)
	return byteEncode(&v, 1, nil)
}

// keyGen is ML-KEM.KeyGen_internal from the 64-byte seed d‖z.
func (p *mlkemParams) keyGen(seed []byte) (ek, dk []byte) {
	ek, dkPke := p.pkeKeyGen(seed[:32])
	dk = append(append(append(dkPke, ek...), mlH(ek)...), seed[32:64]...)
	return ek, dk
}

// checkEK is the encapsulation key check of FIPS 203 section 7.2.
func (p *mlkemParams) checkEK(ek []byte) bool {
	if len(ek) != p.ekSize {
		return false
	}
	for i := 0; i < p.k; i++ {
		if _, ok := byteDecode(ek[384*i:], 12); !ok {
			return false
		}
	}
	return true
}

// encaps is ML-KEM.Encaps; m is the randomness (nil for fresh).
func (p *mlkemParams) encaps(ek, m []byte) (key, ct []byte) {
	if m == nil {
		m = make([]byte, 32)
		_, _ = rand.Read(m)
	}
	key, r := mlG(m, mlH(ek))
	return key, p.pkeEncrypt(ek, m, r)
}

// decaps is ML-KEM.Decaps_internal; the ciphertext must be ctSize bytes.
func (p *mlkemParams) decaps(dk, c []byte) []byte {
	k := p.k
	dkPke, ek := dk[:384*k], dk[384*k:768*k+32]
	h, z := dk[768*k+32:768*k+64], dk[768*k+64:]
	m := p.pkeDecrypt(dkPke, c)
	key, r := mlG(m, h)
	bar := mlJ(z, c)
	if subtle.ConstantTimeCompare(p.pkeEncrypt(ek, m, r), c) != 1 {
		return bar
	}
	return key
}
