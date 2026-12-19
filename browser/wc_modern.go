package browser

// The natives of the Modern Algorithms in WebCrypto draft's symmetric
// algorithms: SHA-3 and the extendable-output digests, KMAC, AES-OCB and
// ChaCha20-Poly1305. The primitives are in wc_symmetric.go.

import (
	"crypto/sha3"
	"crypto/subtle"

	"github.com/adrianliechti/scout/js"
)

// wcSha3 is the SHA3-256/384/512 digest of data, or nil for another name.
func wcSha3(name string, data []byte) []byte {
	switch name {
	case "SHA3-256":
		s := sha3.Sum256(data)
		return s[:]
	case "SHA3-384":
		s := sha3.Sum384(data)
		return s[:]
	case "SHA3-512":
		s := sha3.Sum512(data)
		return s[:]
	}
	return nil
}

// wcXofRate is the rate of a 128- or 256-bit security Keccak function.
func wcXofRate(name string) int {
	if name[len(name)-3:] == "128" {
		return 168
	}
	return 136
}

func (c *Context) installWebCryptoModern(set func(string, func(*js.Call) (js.Value, error)), ab func([]byte) js.Value) {
	opErr := func(msg string) { c.throwDOM("OperationError", msg) }
	arg := func(call *js.Call, i int) []byte { return wcBytes(call.Arg(i)) }

	// (name, data, outputBytes, a, b): cSHAKE (functionName, customization),
	// TurboSHAKE (domainSeparation), KT128/KT256 (customization).
	set("wcXof", func(call *js.Call) (js.Value, error) {
		name, data, n := call.String(0), arg(call, 1), int(toInt(call.Arg(2)))
		rate := wcXofRate(name)
		switch name {
		case "cSHAKE128", "cSHAKE256":
			var h *sha3.SHAKE
			if rate == 168 {
				h = sha3.NewCSHAKE128(arg(call, 3), arg(call, 4))
			} else {
				h = sha3.NewCSHAKE256(arg(call, 3), arg(call, 4))
			}
			h.Write(data)
			out := make([]byte, n)
			h.Read(out)
			return ab(out), nil
		case "TurboSHAKE128", "TurboSHAKE256":
			return ab(turboSHAKE(rate, data, byte(toInt(call.Arg(3))), n)), nil
		case "KT128", "KT256":
			return ab(kangarooTwelve(rate, data, arg(call, 3), n)), nil
		}
		opErr("Unknown extendable-output function.")
		return js.Undefined, nil
	})
	// (name, key, data, outputBytes, customization)
	set("wcKmac", func(call *js.Call) (js.Value, error) {
		return ab(kmac(wcXofRate(call.String(0)), arg(call, 1), arg(call, 2), arg(call, 4), int(toInt(call.Arg(3))))), nil
	})
	set("wcEqual", func(call *js.Call) (js.Value, error) {
		return js.Bool(subtle.ConstantTimeCompare(arg(call, 0), arg(call, 1)) == 1), nil
	})
	// AES-OCB (encrypt, key, iv, additionalData, tagLength bits, data)
	set("wcAesOcb", func(call *js.Call) (js.Value, error) {
		o, ok := newOCB(arg(call, 1))
		if !ok {
			opErr("Invalid AES key length.")
		}
		out, ok := o.crypt(call.Bool(0), arg(call, 2), arg(call, 3), arg(call, 5), int(toInt(call.Arg(4)))/8)
		if !ok {
			opErr("The AES-OCB tag does not match.")
		}
		return ab(out), nil
	})
	// ChaCha20-Poly1305 (encrypt, key, iv, additionalData, data)
	set("wcChaChaPoly", func(call *js.Call) (js.Value, error) {
		out, ok := chachaPoly(call.Bool(0), arg(call, 1), arg(call, 2), arg(call, 3), arg(call, 4))
		if !ok {
			opErr("The ChaCha20-Poly1305 tag does not match.")
		}
		return ab(out), nil
	})
}
