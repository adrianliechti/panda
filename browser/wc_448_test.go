package browser

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// TestX448 checks the RFC 7748 section 6.2 Diffie-Hellman example.
func TestX448(t *testing.T) {
	a := unhex(t, "9a8f4925d1519f5775cf46b04b5800d4ee9ee8bae8bc5565d498c28dd9c9baf574a9419744897391006382a6f127ab1d9ac2d8c0a598726b")
	b := unhex(t, "1c306a7ac2a0e2e0990b294470cba339e6453772b075811d8fad0d1d6927c120bb5ee8972b0d3e21374c9c921b09d1b0366f10b65173992d")
	pa := x448(a, x448Base)
	if hex.EncodeToString(pa) != "9b08f7cc31b7e3e67d22d5aea121074a273bd2b83de09c63faa73d2c22c5d9bbc836647241d953d40c5b12da88120d53177f80e532c41fa0" {
		t.Fatalf("alice public %x", pa)
	}
	pb := x448(b, x448Base)
	k := x448(a, pb)
	if !bytes.Equal(k, x448(b, pa)) || hex.EncodeToString(k) != "07fff4181ac6cc95ec1c16a94a0f74d12da232ce40a77552281d282bb60c0b56fd2464c335543936521c24403085d59a449a5037514a879d" {
		t.Fatalf("shared %x", k)
	}
}

// TestEd448 checks RFC 8032 section 7.4 test vectors.
func TestEd448(t *testing.T) {
	for _, v := range []struct{ priv, pub, msg, ctx, sig string }{
		{
			"6c82a562cb808d10d632be89c8513ebf6c929f34ddfa8c9f63c9960ef6e348a3528c8a3fcc2f044e39a3fc5b94492f8f032e7549a20098f95b",
			"5fd7449b59b461fd2ce787ec616ad46a1da1342485a70e1f8a0ea75d80e96778edf124769b46c7061bd6783df1e50f6cd1fa1abeafe8256180",
			"", "",
			"533a37f6bbe457251f023c0d88f976ae2dfb504a843e34d2074fd823d41a591f2b233f034f628281f2fd7a22ddd47d7828c59bd0a21bfd3980ff0d2028d4b18a9df63e006c5d1c2d345b925d8dc00b4104852db99ac5c7cdda8530a113a0f4dbb61149f05a7363268c71d95808ff2e652600",
		},
		{
			"c4eab05d357007c632f3dbb48489924d552b08fe0c353a0d4a1f00acda2c463afbea67c5e8d2877c5e3bc397a659949ef8021e954e0a12274e",
			"43ba28f430cdff456ae531545f7ecd0ac834a55d9358c0372bfa0c6c6798c0866aea01eb00742802b8438ea4cb82169c235160627b4c3a9480",
			"03", "666f6f",
			"d4f8f6131770dd46f40867d6fd5d5055de43541f8c5e35abbcd001b32a89f7d2151f7647f11d8ca2ae279fb842d607217fce6e042f6815ea000c85741de5c8da1144a6a1aba7f96de42505d7a7298524fda538fccbbb754f578c1cad10d54d0d5428407e85dcbc98a49155c13764e66c3c00",
		},
	} {
		priv := unhex(t, v.priv)
		if got := hex.EncodeToString(ed448Public(priv)); got != v.pub {
			t.Fatalf("public %s", got)
		}
		sig := ed448Sign(priv, unhex(t, v.msg), unhex(t, v.ctx))
		if hex.EncodeToString(sig) != v.sig {
			t.Fatalf("signature %x", sig)
		}
		if !ed448Verify(unhex(t, v.pub), unhex(t, v.msg), sig, unhex(t, v.ctx)) {
			t.Fatal("verify failed")
		}
		sig[3] ^= 1
		if ed448Verify(unhex(t, v.pub), unhex(t, v.msg), sig, unhex(t, v.ctx)) {
			t.Fatal("verify accepted a bad signature")
		}
	}
}
