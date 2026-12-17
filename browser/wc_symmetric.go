package browser

// Symmetric primitives of the Modern Algorithms in WebCrypto draft that the
// standard library lacks: TurboSHAKE and KangarooTwelve (RFC 9861), KMAC
// (SP 800-185), AES-OCB (RFC 7253) and ChaCha20-Poly1305 (RFC 8439).

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha3"
	"crypto/subtle"
	"encoding/binary"
	"math/big"
	"math/bits"
)

// ---------------------------------------------------------------------------
// Keccak-p[1600, n] and TurboSHAKE

var keccakRC = [24]uint64{
	0x0000000000000001, 0x0000000000008082, 0x800000000000808a, 0x8000000080008000,
	0x000000000000808b, 0x0000000080000001, 0x8000000080008081, 0x8000000000008009,
	0x000000000000008a, 0x0000000000000088, 0x0000000080008009, 0x000000008000000a,
	0x000000008000808b, 0x800000000000008b, 0x8000000000008089, 0x8000000000008003,
	0x8000000000008002, 0x8000000000000080, 0x000000000000800a, 0x800000008000000a,
	0x8000000080008081, 0x8000000000008080, 0x0000000080000001, 0x8000000080008008,
}

var keccakRot = [25]int{0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8, 18, 2, 61, 56, 14}

// keccakP applies the last rounds rounds of Keccak-f[1600] (12 for
// TurboSHAKE).
func keccakP(a *[25]uint64, rounds int) {
	for r := 24 - rounds; r < 24; r++ {
		var c [5]uint64
		for x := 0; x < 5; x++ {
			c[x] = a[x] ^ a[x+5] ^ a[x+10] ^ a[x+15] ^ a[x+20]
		}
		for x := 0; x < 5; x++ {
			d := c[(x+4)%5] ^ bits.RotateLeft64(c[(x+1)%5], 1)
			for y := 0; y < 25; y += 5 {
				a[y+x] ^= d
			}
		}
		var b [25]uint64
		for x := 0; x < 5; x++ {
			for y := 0; y < 5; y++ {
				b[y+5*((2*x+3*y)%5)] = bits.RotateLeft64(a[x+5*y], keccakRot[x+5*y])
			}
		}
		for y := 0; y < 25; y += 5 {
			for x := 0; x < 5; x++ {
				a[y+x] = b[y+x] ^ (^b[y+(x+1)%5] & b[y+(x+2)%5])
			}
		}
		a[0] ^= keccakRC[r]
	}
}

// turboSHAKE is TurboSHAKE128 (rate 168) or TurboSHAKE256 (rate 136) of msg
// with domain separation byte d, n bytes long.
func turboSHAKE(rate int, msg []byte, d byte, n int) []byte {
	var a [25]uint64
	block := make([]byte, rate)
	absorb := func(blk []byte) {
		for i := 0; i < rate/8; i++ {
			a[i] ^= binary.LittleEndian.Uint64(blk[i*8:])
		}
		keccakP(&a, 12)
	}
	for len(msg) >= rate {
		absorb(msg[:rate])
		msg = msg[rate:]
	}
	clear(block)
	copy(block, msg)
	block[len(msg)] ^= d
	block[rate-1] ^= 0x80
	absorb(block)
	out := make([]byte, 0, n)
	for {
		for i := 0; i < rate/8; i++ {
			binary.LittleEndian.PutUint64(block[i*8:], a[i])
		}
		take := min(rate, n-len(out))
		out = append(out, block[:take]...)
		if len(out) == n {
			return out
		}
		keccakP(&a, 12)
	}
}

// kangarooTwelve is KT128 (rate 168) or KT256 (rate 136).
func kangarooTwelve(rate int, msg, custom []byte, n int) []byte {
	cvLen := 32
	if rate == 136 {
		cvLen = 64
	}
	s := append(append(append([]byte{}, msg...), custom...), lengthEncode(uint64(len(custom)))...)
	const chunk = 8192
	if len(s) <= chunk {
		return turboSHAKE(rate, s, 0x07, n)
	}
	node := append(append([]byte{}, s[:chunk]...), 0x03, 0, 0, 0, 0, 0, 0, 0)
	k := 0
	for off := chunk; off < len(s); off += chunk {
		node = append(node, turboSHAKE(rate, s[off:min(off+chunk, len(s))], 0x0B, cvLen)...)
		k++
	}
	node = append(node, lengthEncode(uint64(k))...)
	node = append(node, 0xff, 0xff)
	return turboSHAKE(rate, node, 0x06, n)
}

// lengthEncode is RFC 9861's length_encode: big-endian bytes without
// leading zeros, then their count.
func lengthEncode(x uint64) []byte {
	var b []byte
	for ; x > 0; x >>= 8 {
		b = append([]byte{byte(x)}, b...)
	}
	return append(b, byte(len(b)))
}

// ---------------------------------------------------------------------------
// KMAC

func leftEncode(x uint64) []byte {
	var b []byte
	for v := x; v > 0; v >>= 8 {
		b = append([]byte{byte(v)}, b...)
	}
	if len(b) == 0 {
		b = []byte{0}
	}
	return append([]byte{byte(len(b))}, b...)
}

func rightEncode(x uint64) []byte {
	b := leftEncode(x)
	return append(b[1:], b[0])
}

// kmac computes KMAC128 (rate 168) or KMAC256 (rate 136) with an output of
// n bytes.
func kmac(rate int, key, msg, custom []byte, n int) []byte {
	var h *sha3.SHAKE
	if rate == 168 {
		h = sha3.NewCSHAKE128([]byte("KMAC"), custom)
	} else {
		h = sha3.NewCSHAKE256([]byte("KMAC"), custom)
	}
	enc := append(leftEncode(uint64(len(key))*8), key...)
	pad := append(leftEncode(uint64(rate)), enc...)
	for len(pad)%rate != 0 {
		pad = append(pad, 0)
	}
	h.Write(pad)
	h.Write(msg)
	h.Write(rightEncode(uint64(n) * 8))
	out := make([]byte, n)
	h.Read(out)
	return out
}

// ---------------------------------------------------------------------------
// AES-OCB

type ocb struct {
	b             cipher.Block
	lStar, lDolar [16]byte
	l             [][16]byte
}

func ocbDouble(s [16]byte) [16]byte {
	var out [16]byte
	carry := s[0] >> 7
	for i := 0; i < 15; i++ {
		out[i] = s[i]<<1 | s[i+1]>>7
	}
	out[15] = s[15] << 1
	if carry != 0 {
		out[15] ^= 0x87
	}
	return out
}

func newOCB(key []byte) (*ocb, bool) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, false
	}
	o := &ocb{b: b}
	b.Encrypt(o.lStar[:], make([]byte, 16))
	o.lDolar = ocbDouble(o.lStar)
	o.l = [][16]byte{ocbDouble(o.lDolar)}
	return o, true
}

func (o *ocb) li(i int) [16]byte {
	for len(o.l) <= i {
		o.l = append(o.l, ocbDouble(o.l[len(o.l)-1]))
	}
	return o.l[i]
}

func xor16(a, b []byte) {
	for i := 0; i < 16; i++ {
		a[i] ^= b[i]
	}
}

func (o *ocb) hash(a []byte) [16]byte {
	var sum, off [16]byte
	var tmp [16]byte
	i := 1
	for ; len(a) >= 16; i++ {
		l := o.li(bits.TrailingZeros(uint(i)))
		xor16(off[:], l[:])
		copy(tmp[:], a[:16])
		xor16(tmp[:], off[:])
		o.b.Encrypt(tmp[:], tmp[:])
		xor16(sum[:], tmp[:])
		a = a[16:]
	}
	if len(a) > 0 {
		xor16(off[:], o.lStar[:])
		clear(tmp[:])
		copy(tmp[:], a)
		tmp[len(a)] = 0x80
		xor16(tmp[:], off[:])
		o.b.Encrypt(tmp[:], tmp[:])
		xor16(sum[:], tmp[:])
	}
	return sum
}

// seal or open (RFC 7253): nonce at most 15 bytes, tag of tagLen bytes.
func (o *ocb) crypt(encrypt bool, nonce, aad, in []byte, tagLen int) ([]byte, bool) {
	var nb [16]byte
	nb[0] = byte((tagLen*8)%128) << 1
	nb[15-len(nonce)] |= 1
	copy(nb[16-len(nonce):], nonce)
	bottom := int(nb[15] & 0x3f)
	nb[15] &= 0xc0
	var ktop [16]byte
	o.b.Encrypt(ktop[:], nb[:])
	stretch := make([]byte, 24)
	copy(stretch, ktop[:])
	for i := 0; i < 8; i++ {
		stretch[16+i] = ktop[i] ^ ktop[i+1]
	}
	// Offset_0 = Stretch[1+bottom..128+bottom]
	var off [16]byte
	byteOff, bitOff := bottom/8, uint(bottom%8)
	for i := 0; i < 16; i++ {
		off[i] = stretch[byteOff+i] << bitOff
		if bitOff > 0 {
			off[i] |= stretch[byteOff+i+1] >> (8 - bitOff)
		}
	}
	var sum [16]byte
	data := in
	if !encrypt {
		if len(in) < tagLen {
			return nil, false
		}
		data = in[:len(in)-tagLen]
	}
	out := make([]byte, 0, len(data)+tagLen)
	var tmp [16]byte
	i := 1
	for ; len(data) >= 16; i++ {
		l := o.li(bits.TrailingZeros(uint(i)))
		xor16(off[:], l[:])
		copy(tmp[:], data[:16])
		xor16(tmp[:], off[:])
		if encrypt {
			xor16(sum[:], data[:16])
			o.b.Encrypt(tmp[:], tmp[:])
		} else {
			o.b.Decrypt(tmp[:], tmp[:])
		}
		xor16(tmp[:], off[:])
		if !encrypt {
			xor16(sum[:], tmp[:])
		}
		out = append(out, tmp[:]...)
		data = data[16:]
	}
	if len(data) > 0 {
		xor16(off[:], o.lStar[:])
		var pad [16]byte
		o.b.Encrypt(pad[:], off[:])
		part := make([]byte, len(data))
		for j := range data {
			part[j] = data[j] ^ pad[j]
		}
		plain := data
		if !encrypt {
			plain = part
		}
		var pp [16]byte
		copy(pp[:], plain)
		pp[len(plain)] = 0x80
		xor16(sum[:], pp[:])
		out = append(out, part...)
	}
	xor16(sum[:], off[:])
	xor16(sum[:], o.lDolar[:])
	o.b.Encrypt(tmp[:], sum[:])
	h := o.hash(aad)
	xor16(tmp[:], h[:])
	tag := tmp[:tagLen]
	if encrypt {
		return append(out, tag...), true
	}
	if subtle.ConstantTimeCompare(tag, in[len(in)-tagLen:]) != 1 {
		return nil, false
	}
	return out, true
}

// ---------------------------------------------------------------------------
// ChaCha20-Poly1305

func chachaBlock(key []byte, counter uint32, nonce []byte) [64]byte {
	var s [16]uint32
	s[0], s[1], s[2], s[3] = 0x61707865, 0x3320646e, 0x79622d32, 0x6b206574
	for i := 0; i < 8; i++ {
		s[4+i] = binary.LittleEndian.Uint32(key[i*4:])
	}
	s[12] = counter
	for i := 0; i < 3; i++ {
		s[13+i] = binary.LittleEndian.Uint32(nonce[i*4:])
	}
	w := s
	qr := func(a, b, c, d int) {
		w[a] += w[b]
		w[d] = bits.RotateLeft32(w[d]^w[a], 16)
		w[c] += w[d]
		w[b] = bits.RotateLeft32(w[b]^w[c], 12)
		w[a] += w[b]
		w[d] = bits.RotateLeft32(w[d]^w[a], 8)
		w[c] += w[d]
		w[b] = bits.RotateLeft32(w[b]^w[c], 7)
	}
	for i := 0; i < 10; i++ {
		qr(0, 4, 8, 12)
		qr(1, 5, 9, 13)
		qr(2, 6, 10, 14)
		qr(3, 7, 11, 15)
		qr(0, 5, 10, 15)
		qr(1, 6, 11, 12)
		qr(2, 7, 8, 13)
		qr(3, 4, 9, 14)
	}
	var out [64]byte
	for i := range w {
		binary.LittleEndian.PutUint32(out[i*4:], w[i]+s[i])
	}
	return out
}

func chachaXOR(key, nonce []byte, counter uint32, in []byte) []byte {
	out := make([]byte, len(in))
	for off := 0; off < len(in); off += 64 {
		ks := chachaBlock(key, counter, nonce)
		counter++
		for i := off; i < min(off+64, len(in)); i++ {
			out[i] = in[i] ^ ks[i-off]
		}
	}
	return out
}

var poly1305P = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(5))

func poly1305(msg, key []byte) []byte {
	le := func(b []byte) *big.Int {
		r := make([]byte, len(b))
		for i := range b {
			r[len(b)-1-i] = b[i]
		}
		return new(big.Int).SetBytes(r)
	}
	rb := append([]byte{}, key[:16]...)
	rb[3] &= 15
	rb[7] &= 15
	rb[11] &= 15
	rb[15] &= 15
	rb[4] &= 252
	rb[8] &= 252
	rb[12] &= 252
	r, s := le(rb), le(key[16:32])
	acc := new(big.Int)
	for i := 0; i < len(msg); i += 16 {
		blk := append(append([]byte{}, msg[i:min(i+16, len(msg))]...), 1)
		acc.Add(acc, le(blk))
		acc.Mul(acc, r)
		acc.Mod(acc, poly1305P)
	}
	acc.Add(acc, s)
	be := acc.Bytes()
	tag := make([]byte, 16)
	for i := 0; i < 16 && i < len(be); i++ {
		tag[i] = be[len(be)-1-i]
	}
	return tag
}

func chachaPolyMac(otk, aad, ct []byte) []byte {
	pad := func(b []byte) []byte {
		if r := len(b) % 16; r != 0 {
			return append(b, make([]byte, 16-r)...)
		}
		return b
	}
	m := pad(append([]byte{}, aad...))
	m = pad(append(m, ct...))
	m = binary.LittleEndian.AppendUint64(m, uint64(len(aad)))
	m = binary.LittleEndian.AppendUint64(m, uint64(len(ct)))
	return poly1305(m, otk)
}

// chachaPoly is AEAD_CHACHA20_POLY1305 sealing or opening.
func chachaPoly(encrypt bool, key, nonce, aad, in []byte) ([]byte, bool) {
	blk := chachaBlock(key, 0, nonce)
	otk := blk[:32]
	if encrypt {
		ct := chachaXOR(key, nonce, 1, in)
		return append(ct, chachaPolyMac(otk, aad, ct)...), true
	}
	if len(in) < 16 {
		return nil, false
	}
	ct, tag := in[:len(in)-16], in[len(in)-16:]
	if subtle.ConstantTimeCompare(chachaPolyMac(otk, aad, ct), tag) != 1 {
		return nil, false
	}
	return chachaXOR(key, nonce, 1, ct), true
}
