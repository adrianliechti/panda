package browser

import (
	"bytes"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ptn(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

func TestKeccakAgainstSHA3(t *testing.T) {
	// Full-round Keccak with the SHA3 padding matches crypto/sha3.
	msg := ptn(300)
	var a [25]uint64
	rate := 136
	m := append(append([]byte{}, msg...), 0x06)
	for len(m)%rate != 0 {
		m = append(m, 0)
	}
	m[len(m)-1] |= 0x80
	for off := 0; off < len(m); off += rate {
		for i := 0; i < rate/8; i++ {
			a[i] ^= binary.LittleEndian.Uint64(m[off+i*8:])
		}
		keccakP(&a, 24)
	}
	out := make([]byte, 32)
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint64(out[i*8:], a[i])
	}
	want := sha3.Sum256(msg)
	if !bytes.Equal(out, want[:]) {
		t.Fatalf("keccak = %x, want %x", out, want)
	}
}

func TestModernSymmetricVectors(t *testing.T) {
	check := func(name string, got []byte, want string) {
		t.Helper()
		if hex.EncodeToString(got) != want {
			t.Errorf("%s = %x, want %s", name, got, want)
		}
	}
	check("TurboSHAKE128", turboSHAKE(168, nil, 0x1f, 32), "1e415f1c5983aff2169217277d17bb538cd945a397ddec541f1ce41af2c1b74c")
	check("TurboSHAKE128 ptn(17)", turboSHAKE(168, ptn(17), 0x1f, 32), "9c97d036a3bac819db70ede0ca554ec6e4c2a1a4ffbfd9ec269ca6a111161233")
	check("KT128", kangarooTwelve(168, nil, nil, 32), "1ac2d450fc3b4205d19da7bfca1b37513c0803577ac7167f06fe2ce1f0ef39e5")
	check("KT128 ptn(8192)", kangarooTwelve(168, ptn(8192), nil, 32), "48f256f6772f9edfb6a8b661ec92dc93b95ebd05a08a17b39ae3490870c926c3")
	check("KT128 ptn(8192) C", kangarooTwelve(168, ptn(8192), ptn(8189), 32), "3ed12f70fb05ddb58689510ab3e4d23c6c6033849aa01e1d8c220a297fedcd0b")
	key := unhex(t, "404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f")
	check("KMAC128", kmac(168, key, []byte{0, 1, 2, 3}, nil, 32), "e5780b0d3ea6f7d3a429c5706aa43a00fadbd7d49628839e3187243f456ee14e")
	check("KMAC128 S", kmac(168, key, []byte{0, 1, 2, 3}, []byte("My Tagged Application"), 32), "3b1fba963cd8b0b59e8c1a6d71888b7143651af8ba0a7070c0979e2811324aa5")

	o, _ := newOCB(unhex(t, "000102030405060708090a0b0c0d0e0f"))
	c1, _ := o.crypt(true, unhex(t, "bbaa99887766554433221100"), nil, nil, 16)
	check("OCB empty", c1, "785407bfffc8ad9edcc5520ac9111ee6")
	c2, _ := o.crypt(true, unhex(t, "bbaa99887766554433221101"), unhex(t, "0001020304050607"), unhex(t, "0001020304050607"), 16)
	check("OCB 8", c2, "6820b3657b6f615a5725bda0d3b4eb3a257c9af1f8f03009")
	p := ptn(40)
	c3, _ := o.crypt(true, unhex(t, "bbaa99887766554433221107"), ptn(24), p, 12)
	if d, ok := o.crypt(false, unhex(t, "bbaa99887766554433221107"), ptn(24), c3, 12); !ok || !bytes.Equal(d, p) {
		t.Errorf("OCB round trip failed")
	}

	ck := unhex(t, "808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonce := unhex(t, "070000004041424344454647")
	aad := unhex(t, "50515253c0c1c2c3c4c5c6c7")
	msg := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	sealed, _ := chachaPoly(true, ck, nonce, aad, msg)
	check("ChaCha20-Poly1305 tag", sealed[len(sealed)-16:], "1ae10b594f09e26a7e902ecbd0600691")
	if d, ok := chachaPoly(false, ck, nonce, aad, sealed); !ok || !bytes.Equal(d, msg) {
		t.Errorf("ChaCha20-Poly1305 round trip failed")
	}
}
