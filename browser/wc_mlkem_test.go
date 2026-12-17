package browser

import (
	"bytes"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"testing"
)

// TestMlkemAgainstStdlib checks ML-KEM-768 and ML-KEM-1024 key generation,
// encapsulation and decapsulation against crypto/mlkem.
func TestMlkemAgainstStdlib(t *testing.T) {
	for round := 0; round < 4; round++ {
		seed := make([]byte, 64)
		m := make([]byte, 32)
		for i := range seed {
			seed[i] = byte(i*7 + round*31)
		}
		for i := range m {
			m[i] = byte(i*13 + round)
		}
		{
			p := mlkemSets["ML-KEM-768"]
			ek, dk := p.keyGen(seed)
			ref, err := mlkem.NewDecapsulationKey768(seed)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(ek, ref.EncapsulationKey().Bytes()) {
				t.Fatalf("768 ek mismatch")
			}
			wantK, wantC, err := mlkemtest.Encapsulate768(ref.EncapsulationKey(), m)
			if err != nil {
				t.Fatal(err)
			}
			k, c := p.encaps(ek, m)
			if !bytes.Equal(k, wantK) || !bytes.Equal(c, wantC) {
				t.Fatalf("768 encaps mismatch")
			}
			if !bytes.Equal(p.decaps(dk, c), k) {
				t.Fatalf("768 decaps mismatch")
			}
			c[5] ^= 1
			bad := p.decaps(dk, c)
			refBad, _ := ref.Decapsulate(c)
			if !bytes.Equal(bad, refBad) {
				t.Fatalf("768 implicit rejection mismatch")
			}
		}
		{
			p := mlkemSets["ML-KEM-1024"]
			ek, dk := p.keyGen(seed)
			ref, err := mlkem.NewDecapsulationKey1024(seed)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(ek, ref.EncapsulationKey().Bytes()) {
				t.Fatalf("1024 ek mismatch")
			}
			wantK, wantC, err := mlkemtest.Encapsulate1024(ref.EncapsulationKey(), m)
			if err != nil {
				t.Fatal(err)
			}
			k, c := p.encaps(ek, m)
			if !bytes.Equal(k, wantK) || !bytes.Equal(c, wantC) {
				t.Fatalf("1024 encaps mismatch")
			}
			if !bytes.Equal(p.decaps(dk, c), k) {
				t.Fatalf("1024 decaps mismatch")
			}
		}
		{
			p := mlkemSets["ML-KEM-512"]
			ek, dk := p.keyGen(seed)
			if !p.checkEK(ek) || len(dk) != p.dkSize {
				t.Fatalf("512 key sizes")
			}
			k, c := p.encaps(ek, nil)
			if len(c) != p.ctSize || !bytes.Equal(p.decaps(dk, c), k) {
				t.Fatalf("512 round trip")
			}
		}
	}
}
