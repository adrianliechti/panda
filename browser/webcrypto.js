(function (N) {
  'use strict';
  // Web Crypto API (W3C WebCrypto, with the raw-* key formats of the Modern
  // Algorithms draft): Crypto, SubtleCrypto and CryptoKey. Arguments are
  // converted and algorithms normalized here, as WebIDL and the spec order
  // them; the cryptography is the N.wc* natives of webcrypto.go. Every
  // operation runs synchronously and settles the promise it returns.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });

  const domErr = (name, msg) => new DOMException(msg, name);
  const notSupported = (msg = 'Algorithm: Unrecognized name') => domErr('NotSupportedError', msg);
  const syntaxErr = (msg = 'Cannot create a key using the specified key usages.') => domErr('SyntaxError', msg);
  const dataErr = (msg = 'The provided key data is not valid.') => domErr('DataError', msg);
  const accessErr = (msg = 'The requested operation is not valid for the provided key.') => domErr('InvalidAccessError', msg);
  const opErr = (msg = 'The operation failed for an operation-specific reason.') => domErr('OperationError', msg);

  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const isShared = (b) => typeof G.SharedArrayBuffer === 'function' && b instanceof G.SharedArrayBuffer;

  // ---------------------------------------------------------------- WebIDL conversions
  const domString = (v) => {
    if (typeof v === 'symbol') throw new TypeError('Cannot convert a Symbol value to a string.');
    return String(v);
  };
  // [EnforceRange] integer types.
  function enforceRange(v, max, what) {
    const x = Number(v);
    if (!Number.isFinite(x)) throw new TypeError(`${what}: Value is not a finite number.`);
    const t = Math.trunc(x);
    if (t < 0 || t > max) throw new TypeError(`${what}: Value is outside the range [0, ${max}].`);
    return t + 0;
  }
  // A BufferSource (not [AllowShared]); its bytes are copied later.
  function bufferSource(v, what) {
    if (isObject(v)) {
      if (ArrayBuffer.isView(v)) { if (!isShared(v.buffer)) return v; }
      else if (v instanceof ArrayBuffer && !isShared(v)) return v;
    }
    throw new TypeError(`${what} is not of type '(ArrayBuffer or ArrayBufferView)'.`);
  }
  // The bytes a BufferSource holds now, as a new ArrayBuffer (empty once detached).
  function copyBytes(v) {
    if (ArrayBuffer.isView(v)) {
      const b = v.buffer;
      return b.detached ? new ArrayBuffer(0) : b.slice(v.byteOffset, v.byteOffset + v.byteLength);
    }
    return v.detached ? new ArrayBuffer(0) : v.slice(0);
  }
  function sequence(v, what) {
    const method = isObject(v) ? v[Symbol.iterator] : undefined;
    if (typeof method !== 'function') throw new TypeError(`${what} is not iterable.`);
    const it = method.call(v);
    const out = [];
    for (;;) {
      const r = it.next();
      if (r.done) break;
      out.push(r.value);
    }
    return out;
  }

  // KeyUsage, with the KEM usages of the modern algorithms (no algorithm here
  // allows them, so they fail as bad usages rather than as unknown values).
  const USAGES = ['encrypt', 'decrypt', 'sign', 'verify', 'deriveKey', 'deriveBits', 'wrapKey', 'unwrapKey',
    'encapsulateKey', 'encapsulateBits', 'decapsulateKey', 'decapsulateBits'];
  const toUsages = (v) => sequence(v, 'keyUsages').map((u) => {
    const s = domString(u);
    if (!USAGES.includes(s)) throw new TypeError(`The provided value '${s}' is not a valid enum value of type KeyUsage.`);
    return s;
  });
  // Usages in KeyUsage order, without duplicates.
  const ordered = (usages) => USAGES.filter((u) => usages.includes(u));
  const intersect = (usages, allowed) => USAGES.filter((u) => usages.includes(u) && allowed.includes(u));
  const checkUsages = (usages, allowed) => {
    for (const u of usages) if (!allowed.includes(u)) throw syntaxErr();
  };

  const FORMATS = ['raw', 'spki', 'pkcs8', 'jwk', 'raw-public', 'raw-private', 'raw-seed', 'raw-secret'];
  const keyFormat = (v) => {
    const s = domString(v);
    if (!FORMATS.includes(s)) throw new TypeError(`The provided value '${s}' is not a valid enum value of type KeyFormat.`);
    return s;
  };

  const JWK_MEMBERS = ['alg', 'crv', 'd', 'dp', 'dq', 'e', 'ext', 'k', 'key_ops', 'kty', 'n', 'oth', 'p', 'q', 'qi', 'use', 'x', 'y'];
  function jsonWebKey(v) {
    const out = {};
    if (v === undefined || v === null) return out;
    if (!isObject(v)) throw new TypeError('The key data is not a JsonWebKey.');
    for (const m of JWK_MEMBERS) {
      const x = v[m];
      if (x === undefined) continue;
      if (m === 'ext') out.ext = !!x;
      else if (m === 'key_ops') out.key_ops = sequence(x, 'key_ops').map(domString);
      else if (m === 'oth') out.oth = sequence(x, 'oth');
      else out[m] = domString(x);
    }
    return out;
  }
  // importKey's (BufferSource or JsonWebKey) keyData.
  function keyDataArg(v) {
    if (isObject(v) && (v instanceof ArrayBuffer || ArrayBuffer.isView(v) || isShared(v))) return { buffer: bufferSource(v, 'keyData') };
    if (v === undefined || v === null || isObject(v)) return { jwk: jsonWebKey(v) };
    throw new TypeError("keyData is not of type '(ArrayBuffer or ArrayBufferView or JsonWebKey)'.");
  }
  const algorithmIdentifier = (v) => (isObject(v) ? v : domString(v));

  // ---------------------------------------------------------------- CryptoKey
  // Each key object has a record { core, algorithm, usages }: the core (its
  // slots and material) never changes and is shared by clones; algorithm and
  // usages cache the objects the getters return.
  const records = new WeakMap();
  const record = (k) => {
    const r = records.get(k);
    if (!r) throw new TypeError('Illegal invocation');
    return r;
  };
  const core = (k) => record(k).core;
  function algorithmObject(a) {
    const o = { name: a.name };
    if (a.length !== undefined) o.length = a.length;
    if (a.namedCurve !== undefined) o.namedCurve = a.namedCurve;
    if (a.modulusLength !== undefined) {
      o.modulusLength = a.modulusLength;
      o.publicExponent = new Uint8Array(a.publicExponent);
    }
    if (a.hash !== undefined) o.hash = { name: a.hash };
    return o;
  }
  class CryptoKey {
    constructor() { throw new TypeError('Illegal constructor'); }
    get type() { return core(this).type; }
    get extractable() { return core(this).extractable; }
    get algorithm() {
      const r = record(this);
      return r.algorithm || (r.algorithm = algorithmObject(r.core.alg));
    }
    get usages() {
      const r = record(this);
      return r.usages || (r.usages = r.core.usages.slice());
    }
    [N.cloneSym]() { return makeKey(core(this)); }
  }
  tag(CryptoKey, 'CryptoKey');
  // Crossing realms (worker.js): the slots, with the material as bytes.
  if (N.realmCloneSym && N.realmDecoders) {
    define(CryptoKey.prototype, N.realmCloneSym, function () {
      const c = core(this);
      return {
        type: 'CryptoKey',
        data: {
          type: c.type, extractable: c.extractable, alg: c.alg, usages: c.usages.slice(),
          secret: c.secret, der: c.h ? N.wcSerialize(c.h) : undefined,
        },
      };
    });
    N.realmDecoders.CryptoKey = (d) => makeKey({
      type: d.type, extractable: d.extractable, alg: d.alg, usages: d.usages,
      secret: d.secret, h: d.der ? N.wcDeserialize(d.type, d.der) : undefined,
    });
  }
  function makeKey(c) {
    const k = Object.create(CryptoKey.prototype);
    records.set(k, { core: c });
    return k;
  }
  const cryptoKey = (v, what) => {
    if (!records.has(v)) throw new TypeError(`${what} is not of type 'CryptoKey'.`);
    return v;
  };
  function keyPair(alg, extractable, usages, privU, pubU, priv, pub) {
    return {
      privateKey: makeKey({ type: 'private', extractable, alg, usages: intersect(usages, privU), h: priv }),
      publicKey: makeKey({ type: 'public', extractable: true, alg, usages: intersect(usages, pubU), h: pub }),
    };
  }
  const ownHalf = (c, type) => {
    if (c.type !== type) throw accessErr(`The key is not a ${type} key.`);
    return c.h;
  };

  // ---------------------------------------------------------------- JWK helpers
  const b64d = (s) => {
    const b = N.wcB64Decode(s);
    if (b === null) throw dataErr('The JWK member is not valid base64url.');
    return b;
  };
  function jwkChecks(jwk, usages, extractable, use) {
    if (usages.length && jwk.use !== undefined && jwk.use !== use) throw dataErr("The JWK's use does not allow these usages.");
    if (jwk.key_ops !== undefined) {
      if (new Set(jwk.key_ops).size !== jwk.key_ops.length) throw dataErr("The JWK's key_ops has duplicates.");
      for (const u of usages) if (!jwk.key_ops.includes(u)) throw dataErr("The JWK's key_ops does not allow these usages.");
    }
    if (jwk.ext === false && extractable) throw dataErr('The JWK is not extractable.');
  }
  // An exported JWK, its members in lexicographic order.
  function jwkOut(members, c) {
    members.key_ops = c.usages.slice();
    members.ext = c.extractable;
    const out = {};
    for (const k of Object.keys(members).sort()) out[k] = members[k];
    return out;
  }
  function parseJwk(bytes) {
    let jwk;
    try {
      jwk = jsonWebKey(JSON.parse(N.decode(bytes, 'utf-8', false)));
    } catch (e) {
      throw dataErr('The unwrapped key is not a JSON Web Key.');
    }
    if (jwk.kty === undefined) throw dataErr('The JWK has no kty.');
    return jwk;
  }
  const unsupportedFormat = (name, format) => notSupported(`${name} keys do not support the '${format}' format.`);

  // ---------------------------------------------------------------- algorithms
  const HASH_LEN = { 'SHA-1': 20, 'SHA-256': 32, 'SHA-384': 48, 'SHA-512': 64 };
  const BLOCK_BITS = { 'SHA-1': 512, 'SHA-256': 512, 'SHA-384': 1024, 'SHA-512': 1024 };
  const ALG = {};

  // AES-CTR, AES-CBC, AES-GCM, AES-KW
  function aesCipher(mode, encrypt, p, c, bytes) {
    if (mode === 'CBC') return N.wcAesCbc(encrypt, c.secret, p.iv, bytes);
    if (mode === 'CTR') {
      if (p.counter.byteLength !== 16) throw opErr('The AES-CTR counter must be 16 bytes.');
      if (p.length === 0 || p.length > 128) throw opErr('The AES-CTR length must be between 1 and 128.');
      return N.wcAesCtr(c.secret, p.counter, p.length, bytes);
    }
    const tagLength = p.tagLength === undefined ? 128 : p.tagLength;
    if (![32, 64, 96, 104, 112, 120, 128].includes(tagLength)) throw opErr('The AES-GCM tag length is not valid.');
    return N.wcAesGcm(encrypt, c.secret, p.iv, p.additionalData === undefined ? null : p.additionalData, tagLength, bytes);
  }
  for (const mode of ['CTR', 'CBC', 'GCM', 'KW']) {
    const name = 'AES-' + mode;
    const allowed = mode === 'KW' ? ['wrapKey', 'unwrapKey'] : ['encrypt', 'decrypt', 'wrapKey', 'unwrapKey'];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, allowed);
        if (![128, 192, 256].includes(p.length)) throw opErr('The AES key length must be 128, 192 or 256 bits.');
        return makeKey({ type: 'secret', extractable, alg: { name, length: p.length }, usages: ordered(usages), secret: N.wcRandom(p.length / 8) });
      },
      importKey(format, data, p, usages, extractable) {
        checkUsages(usages, allowed);
        let bytes;
        if (format === 'raw' || format === 'raw-secret') bytes = data;
        else if (format === 'jwk') {
          if (data.kty !== 'oct') throw dataErr("The JWK's kty must be 'oct'.");
          if (data.k === undefined) throw dataErr('The JWK has no k.');
          bytes = b64d(data.k);
          if (data.alg !== undefined && data.alg !== `A${bytes.byteLength * 8}${mode}`) throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, 'enc');
        } else throw unsupportedFormat(name, format);
        if (![16, 24, 32].includes(bytes.byteLength)) throw dataErr('AES key data must be 128, 192 or 256 bits.');
        return { type: 'secret', alg: { name, length: bytes.byteLength * 8 }, secret: bytes };
      },
      exportKey(format, c) {
        if (format === 'raw' || format === 'raw-secret') return c.secret.slice(0);
        if (format === 'jwk') return jwkOut({ kty: 'oct', k: N.wcB64Encode(c.secret), alg: `A${c.alg.length}${mode}` }, c);
        throw unsupportedFormat(name, format);
      },
      keyLength(p) {
        if (![128, 192, 256].includes(p.length)) throw opErr('The AES key length must be 128, 192 or 256 bits.');
        return p.length;
      },
    };
    if (mode === 'KW') {
      A.wrap = (p, c, bytes) => N.wcAesKw(true, c.secret, bytes);
      A.unwrap = (p, c, bytes) => N.wcAesKw(false, c.secret, bytes);
    } else {
      A.encrypt = (p, c, bytes) => aesCipher(mode, true, p, c, bytes);
      A.decrypt = (p, c, bytes) => aesCipher(mode, false, p, c, bytes);
    }
  }

  // HMAC
  const hsAlg = (hash) => 'HS' + hash.slice(4);
  ALG.HMAC = {
    generate(p, extractable, usages) {
      checkUsages(usages, ['sign', 'verify']);
      let length;
      if (p.length === undefined) length = BLOCK_BITS[p.hash];
      else if (p.length !== 0) length = p.length;
      else throw opErr('The HMAC key length must not be zero.');
      if (length > 65536) throw opErr('The HMAC key length is too large.');
      const bytes = new Uint8Array(N.wcRandom(Math.ceil(length / 8)));
      if (length % 8) bytes[bytes.length - 1] &= (0xff << (8 - (length % 8))) & 0xff;
      return makeKey({ type: 'secret', extractable, alg: { name: 'HMAC', length, hash: p.hash }, usages: ordered(usages), secret: bytes.buffer });
    },
    importKey(format, data, p, usages, extractable) {
      checkUsages(usages, ['sign', 'verify']);
      let bytes;
      if (format === 'raw' || format === 'raw-secret') bytes = data;
      else if (format === 'jwk') {
        if (data.kty !== 'oct') throw dataErr("The JWK's kty must be 'oct'.");
        if (data.k === undefined) throw dataErr('The JWK has no k.');
        bytes = b64d(data.k);
        if (data.alg !== undefined && data.alg !== hsAlg(p.hash)) throw dataErr("The JWK's alg does not match.");
        jwkChecks(data, usages, extractable, 'sig');
      } else throw unsupportedFormat('HMAC', format);
      let length = bytes.byteLength * 8;
      if (length === 0) throw dataErr('HMAC key data must not be empty.');
      if (p.length !== undefined) {
        if (p.length > length || p.length <= length - 8) throw dataErr('The HMAC key length does not match the key data.');
        length = p.length;
      }
      return { type: 'secret', alg: { name: 'HMAC', length, hash: p.hash }, secret: bytes };
    },
    exportKey(format, c) {
      if (format === 'raw' || format === 'raw-secret') return c.secret.slice(0);
      if (format === 'jwk') return jwkOut({ kty: 'oct', k: N.wcB64Encode(c.secret), alg: hsAlg(c.alg.hash) }, c);
      throw unsupportedFormat('HMAC', format);
    },
    keyLength(p) {
      if (p.length === undefined) return BLOCK_BITS[p.hash];
      if (p.length !== 0) return p.length;
      throw new TypeError('The HMAC key length must not be zero.');
    },
    sign: (p, c, data) => N.wcHmac(c.alg.hash, c.secret, data),
    verify: (p, c, signature, data) => N.wcHmacVerify(c.alg.hash, c.secret, signature, data),
  };

  // HKDF, PBKDF2: raw import and derivation only.
  for (const name of ['HKDF', 'PBKDF2']) {
    ALG[name] = {
      importKey(format, data, p, usages, extractable) {
        if (format !== 'raw' && format !== 'raw-secret') throw unsupportedFormat(name, format);
        checkUsages(usages, ['deriveKey', 'deriveBits']);
        if (extractable) throw syntaxErr(`${name} keys are not extractable.`);
        return { type: 'secret', alg: { name }, secret: data };
      },
      keyLength: () => null,
      deriveBits(p, c, length) {
        if (length === null) throw opErr(`${name} needs a length.`);
        if (length % 8) throw opErr('The length must be a multiple of 8.');
        const size = length / 8;
        if (name === 'HKDF') {
          if (size > 255 * HASH_LEN[p.hash]) throw opErr('The length is too large for HKDF.');
          return N.wcHkdf(p.hash, c.secret, p.salt, p.info, size);
        }
        if (p.iterations === 0) throw opErr('PBKDF2 needs at least one iteration.');
        // The derivation blocks the page: cap its cost (hash blocks times iterations).
        if (Math.ceil(size / HASH_LEN[p.hash]) * p.iterations > 2 ** 24) throw opErr('The PBKDF2 derivation is too costly.');
        return N.wcPbkdf2(p.hash, c.secret, p.salt, p.iterations, size);
      },
    };
  }

  // ECDH and X25519 derivation.
  function sharedBits(p, c, length) {
    if (c.type !== 'private') throw accessErr('The base key is not a private key.');
    const pub = core(p.public);
    if (pub.type !== 'public') throw accessErr('The public member is not a public key.');
    if (pub.alg.name !== c.alg.name) throw accessErr('The public key is not of the same algorithm.');
    if (pub.alg.namedCurve !== c.alg.namedCurve) throw accessErr('The public key is not on the same curve.');
    const secret = N.wcDerive(c.h, pub.h);
    if (length === null) return secret;
    if (length > secret.byteLength * 8) throw opErr('The length is larger than the shared secret.');
    const out = new Uint8Array(secret.slice(0, Math.ceil(length / 8)));
    if (length % 8) out[out.length - 1] &= (0xff << (8 - (length % 8))) & 0xff;
    return out.buffer;
  }

  // ECDSA, ECDH
  const EC_CURVES = ['P-256', 'P-384', 'P-521'];
  const ES_ALG = { 'P-256': 'ES256', 'P-384': 'ES384', 'P-521': 'ES512' };
  for (const name of ['ECDSA', 'ECDH']) {
    const dsa = name === 'ECDSA';
    const privU = dsa ? ['sign'] : ['deriveKey', 'deriveBits'];
    const pubU = dsa ? ['verify'] : [];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        if (!EC_CURVES.includes(p.namedCurve)) throw notSupported('Unsupported named curve.');
        const [priv, pub] = N.wcEcGenerate(p.namedCurve);
        return keyPair({ name, namedCurve: p.namedCurve }, extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        const curve = p.namedCurve;
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki('EC', data, curve);
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8('EC', data, curve);
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'EC') throw dataErr("The JWK's kty must be 'EC'.");
          jwkChecks(data, usages, extractable, dsa ? 'sig' : 'enc');
          if (dsa && data.alg !== undefined && data.alg !== ES_ALG[curve]) throw dataErr("The JWK's alg does not match.");
          if (data.crv !== curve) throw dataErr("The JWK's crv does not match.");
          if (!EC_CURVES.includes(curve)) throw notSupported('Unsupported named curve.');
          h = N.wcImportEcJwk(curve, data.x, data.y, type === 'private' ? data.d : undefined);
        } else if (format === 'raw' || format === 'raw-public') {
          checkUsages(usages, pubU);
          if (!EC_CURVES.includes(curve)) throw notSupported('Unsupported named curve.');
          type = 'public';
          h = N.wcImportEcRaw(curve, data);
        } else throw unsupportedFormat(name, format);
        return { type, alg: { name, namedCurve: curve }, h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'raw' || format === 'raw-public') return N.wcExport('raw', ownHalf(c, 'public'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'EC', crv: c.alg.namedCurve, x: m.x, y: m.y };
          if (c.type === 'private') j.d = m.d;
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    if (dsa) {
      A.sign = (p, c, data) => N.wcEcSign(p.hash, ownHalf(c, 'private'), data);
      A.verify = (p, c, signature, data) => N.wcEcVerify(p.hash, ownHalf(c, 'public'), signature, data);
    } else A.deriveBits = sharedBits;
  }

  // RSASSA-PKCS1-v1_5, RSA-PSS, RSA-OAEP
  for (const name of ['RSASSA-PKCS1-v1_5', 'RSA-PSS', 'RSA-OAEP']) {
    const oaep = name === 'RSA-OAEP';
    const privU = oaep ? ['decrypt', 'unwrapKey'] : ['sign'];
    const pubU = oaep ? ['encrypt', 'wrapKey'] : ['verify'];
    const jwkAlg = (hash) => (oaep
      ? (hash === 'SHA-1' ? 'RSA-OAEP' : 'RSA-OAEP-' + hash.slice(4))
      : (name === 'RSA-PSS' ? 'PS' : 'RS') + hash.slice(4));
    const rsaAlg = (h, hash) => {
      const [modulusLength, e] = N.wcRsaInfo(h);
      return { name, modulusLength, publicExponent: new Uint8Array(e), hash };
    };
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        const [priv, pub] = N.wcRsaGenerate(p.modulusLength, p.publicExponent);
        return keyPair(rsaAlg(pub, p.hash), extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki('RSA', data, '');
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8('RSA', data, '');
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'RSA') throw dataErr("The JWK's kty must be 'RSA'.");
          jwkChecks(data, usages, extractable, oaep ? 'enc' : 'sig');
          if (data.alg !== undefined && data.alg !== jwkAlg(p.hash)) throw dataErr("The JWK's alg does not match.");
          if (data.oth !== undefined) throw dataErr('Multi-prime RSA keys are not supported.');
          h = N.wcImportRsaJwk(data.n, data.e, data.d, data.p, data.q, data.dp, data.dq, data.qi);
        } else throw unsupportedFormat(name, format);
        return { type, alg: rsaAlg(h, p.hash), h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'RSA', n: m.n, e: m.e, alg: jwkAlg(c.alg.hash) };
          if (c.type === 'private') for (const k of ['d', 'p', 'q', 'dp', 'dq', 'qi']) j[k] = m[k];
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    if (oaep) {
      const label = (p) => (p.label === undefined ? null : p.label);
      A.encrypt = (p, c, data) => N.wcRsaOaep(true, c.alg.hash, ownHalf(c, 'public'), label(p), data);
      A.decrypt = (p, c, data) => N.wcRsaOaep(false, c.alg.hash, ownHalf(c, 'private'), label(p), data);
    } else if (name === 'RSA-PSS') {
      A.sign = (p, c, data) => N.wcRsaPssSign(c.alg.hash, ownHalf(c, 'private'), p.saltLength, data);
      A.verify = (p, c, signature, data) => N.wcRsaPssVerify(c.alg.hash, ownHalf(c, 'public'), p.saltLength, signature, data);
    } else {
      A.sign = (p, c, data) => N.wcRsaPkcs1Sign(c.alg.hash, ownHalf(c, 'private'), data);
      A.verify = (p, c, signature, data) => N.wcRsaPkcs1Verify(c.alg.hash, ownHalf(c, 'public'), signature, data);
    }
  }

  // Ed25519, X25519
  for (const name of ['Ed25519', 'X25519']) {
    const ed = name === 'Ed25519';
    const privU = ed ? ['sign'] : ['deriveKey', 'deriveBits'];
    const pubU = ed ? ['verify'] : [];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        const [priv, pub] = ed ? N.wcEdGenerate() : N.wcXGenerate();
        return keyPair({ name }, extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki(name, data, '');
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8(name, data, '');
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'OKP') throw dataErr("The JWK's kty must be 'OKP'.");
          if (data.crv !== name) throw dataErr("The JWK's crv does not match.");
          if (ed && data.alg !== undefined && data.alg !== 'Ed25519' && data.alg !== 'EdDSA') throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, ed ? 'sig' : 'enc');
          if (data.x === undefined) throw dataErr('The JWK has no x.');
          h = N.wcImportOkpJwk(name, data.x, type === 'private' ? data.d : undefined);
        } else if (format === 'raw' || format === 'raw-public') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportOkpRaw(name, data);
        } else throw unsupportedFormat(name, format);
        return { type, alg: { name }, h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'raw' || format === 'raw-public') return N.wcExport('raw', ownHalf(c, 'public'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'OKP', crv: name, x: m.x };
          if (ed) j.alg = 'Ed25519';
          if (c.type === 'private') j.d = m.d;
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    if (ed) {
      A.sign = (p, c, data) => N.wcEdSign(ownHalf(c, 'private'), data);
      A.verify = (p, c, signature, data) => N.wcEdVerify(ownHalf(c, 'public'), signature, data);
    } else A.deriveBits = sharedBits;
  }

  // Ed448 and X448 are recognized (their usages are checked) but not implemented.
  for (const [name, allowed] of [['Ed448', ['sign', 'verify']], ['X448', ['deriveKey', 'deriveBits']]]) {
    ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, allowed);
        throw notSupported(`${name} is not supported.`);
      },
    };
  }

  // ---------------------------------------------------------------- normalization
  // Dictionary members in WebIDL conversion order: inherited dictionaries
  // first, then lexicographic. [member, type, required]
  const DICTS = {
    None: [],
    RsaHashedKeyGenParams: [['modulusLength', 'ulong', true], ['publicExponent', 'bigint', true], ['hash', 'hash', true]],
    RsaHashedImportParams: [['hash', 'hash', true]],
    RsaPssParams: [['saltLength', 'ulong', true]],
    RsaOaepParams: [['label', 'buffer', false]],
    EcdsaParams: [['hash', 'hash', true]],
    EcKeyGenParams: [['namedCurve', 'string', true]],
    EcKeyImportParams: [['namedCurve', 'string', true]],
    EcdhKeyDeriveParams: [['public', 'key', true]],
    AesCtrParams: [['counter', 'buffer', true], ['length', 'octet', true]],
    AesCbcParams: [['iv', 'buffer', true]],
    AesGcmParams: [['additionalData', 'buffer', false], ['iv', 'buffer', true], ['tagLength', 'octet', false]],
    AesKeyGenParams: [['length', 'ushort', true]],
    AesDerivedKeyParams: [['length', 'ushort', true]],
    HmacImportParams: [['hash', 'hash', true], ['length', 'ulong', false]],
    HmacKeyGenParams: [['hash', 'hash', true], ['length', 'ulong', false]],
    HkdfParams: [['hash', 'hash', true], ['info', 'buffer', true], ['salt', 'buffer', true]],
    Pbkdf2Params: [['hash', 'hash', true], ['iterations', 'ulong', true], ['salt', 'buffer', true]],
  };
  const each = (names, dict) => Object.fromEntries(names.map((n) => [n, dict]));
  const AES = ['AES-CTR', 'AES-CBC', 'AES-GCM', 'AES-KW'];
  const RSA = ['RSASSA-PKCS1-v1_5', 'RSA-PSS', 'RSA-OAEP'];
  const CIPHERS = { 'RSA-OAEP': 'RsaOaepParams', 'AES-CTR': 'AesCtrParams', 'AES-CBC': 'AesCbcParams', 'AES-GCM': 'AesGcmParams' };
  const SIGNERS = { 'RSASSA-PKCS1-v1_5': 'None', 'RSA-PSS': 'RsaPssParams', ECDSA: 'EcdsaParams', Ed25519: 'None', HMAC: 'None' };
  // The registered algorithms of each operation, and their params dictionary.
  const REGISTRY = {
    encrypt: CIPHERS,
    decrypt: CIPHERS,
    sign: SIGNERS,
    verify: SIGNERS,
    digest: each(['SHA-1', 'SHA-256', 'SHA-384', 'SHA-512'], 'None'),
    deriveBits: { ECDH: 'EcdhKeyDeriveParams', X25519: 'EcdhKeyDeriveParams', HKDF: 'HkdfParams', PBKDF2: 'Pbkdf2Params' },
    wrapKey: { 'AES-KW': 'None' },
    unwrapKey: { 'AES-KW': 'None' },
    generateKey: {
      ...each(RSA, 'RsaHashedKeyGenParams'), ECDSA: 'EcKeyGenParams', ECDH: 'EcKeyGenParams',
      Ed25519: 'None', X25519: 'None', Ed448: 'None', X448: 'None', ...each(AES, 'AesKeyGenParams'), HMAC: 'HmacKeyGenParams',
    },
    importKey: {
      ...each(RSA, 'RsaHashedImportParams'), ECDSA: 'EcKeyImportParams', ECDH: 'EcKeyImportParams',
      Ed25519: 'None', X25519: 'None', ...each(AES, 'None'), HMAC: 'HmacImportParams', HKDF: 'None', PBKDF2: 'None',
    },
    'get key length': { ...each(AES, 'AesDerivedKeyParams'), HMAC: 'HmacImportParams', HKDF: 'None', PBKDF2: 'None' },
  };
  // ASCII case-insensitive, as the spec matches names (U+212A KELVIN SIGN is not "k").
  const asciiLower = (s) => s.replace(/[A-Z]+/g, (c) => c.toLowerCase());
  function lookup(op, name) {
    const l = asciiLower(name);
    for (const k of Object.keys(REGISTRY[op])) if (asciiLower(k) === l) return k;
    return null;
  }
  // The algorithm's name, read once.
  function algorithmName(alg) {
    const obj = typeof alg === 'string' ? { name: alg } : alg;
    const raw = obj.name;
    if (raw === undefined) throw new TypeError("Algorithm: name: Missing or not a string.");
    return [obj, domString(raw)];
  }
  function normalize(op, alg) {
    const [obj, name] = algorithmName(alg);
    return convert(op, obj, name);
  }
  // wrapKey/unwrapKey fall back to encrypt/decrypt for algorithms without them.
  function normalizeWrap(op, fallback, alg) {
    const [obj, name] = algorithmName(alg);
    return convert(lookup(op, name) ? op : fallback, obj, name);
  }
  function convert(op, alg, name) {
    const canonical = lookup(op, name);
    if (!canonical) throw notSupported();
    const dict = REGISTRY[op][canonical];
    const out = { name: canonical };
    const later = [];
    for (const [m, type, required] of DICTS[dict]) {
      const v = alg[m];
      if (v === undefined) {
        if (required) throw new TypeError(`${dict}: Missing required member '${m}'.`);
        continue;
      }
      switch (type) {
        case 'ulong': out[m] = enforceRange(v, 0xffffffff, m); break;
        case 'ushort': out[m] = enforceRange(v, 0xffff, m); break;
        case 'octet': out[m] = enforceRange(v, 0xff, m); break;
        case 'string': out[m] = domString(v); break;
        case 'key': out[m] = cryptoKey(v, m); break;
        case 'hash': out[m] = algorithmIdentifier(v); later.push([m, type]); break;
        case 'bigint':
          if (!(v instanceof Uint8Array) || isShared(v.buffer)) throw new TypeError(`${m} is not of type 'Uint8Array'.`);
          out[m] = v; later.push([m, type]); break;
        default: out[m] = bufferSource(v, m); later.push([m, type]);
      }
    }
    // Once the dictionary is read: copy its buffers, normalize its hash.
    for (const [m, type] of later) {
      if (type === 'hash') out[m] = normalize('digest', out[m]).name;
      else if (type === 'bigint') out[m] = new Uint8Array(copyBytes(out[m]));
      else out[m] = copyBytes(out[m]);
    }
    return out;
  }

  // ---------------------------------------------------------------- SubtleCrypto
  const run = (fn) => {
    try {
      return Promise.resolve(fn());
    } catch (e) {
      return Promise.reject(e);
    }
  };
  function checkKey(p, c, usage) {
    if (p.name !== c.alg.name) throw accessErr(`The key is not a ${p.name} key.`);
    if (!c.usages.includes(usage)) throw accessErr(`The key does not allow '${usage}'.`);
  }
  function importKeyOp(format, data, p, extractable, usages) {
    const r = ALG[p.name].importKey(format, data, p, usages, extractable);
    if (r.type !== 'public' && usages.length === 0) throw syntaxErr();
    return makeKey({ type: r.type, extractable, alg: r.alg, usages: ordered(usages), secret: r.secret, h: r.h });
  }
  function exportKeyOp(format, c) {
    const A = ALG[c.alg.name];
    if (!A.exportKey) throw notSupported(`${c.alg.name} keys can't be exported.`);
    if (!c.extractable) throw accessErr('The key is not extractable.');
    return A.exportKey(format, c);
  }
  function cipher(op, algorithm, key, data) {
    const alg = algorithmIdentifier(algorithm);
    const k = cryptoKey(key, 'key');
    const d = bufferSource(data, 'data');
    const p = normalize(op, alg);
    const bytes = copyBytes(d);
    const c = core(k);
    checkKey(p, c, op);
    return ALG[p.name][op](p, c, bytes);
  }

  class SubtleCrypto {
    constructor() { throw new TypeError('Illegal constructor'); }
    encrypt(algorithm, key, data) { return run(() => cipher('encrypt', algorithm, key, data)); }
    decrypt(algorithm, key, data) { return run(() => cipher('decrypt', algorithm, key, data)); }
    sign(algorithm, key, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(key, 'key');
        const d = bufferSource(data, 'data');
        const p = normalize('sign', alg);
        const bytes = copyBytes(d);
        const c = core(k);
        checkKey(p, c, 'sign');
        return ALG[p.name].sign(p, c, bytes);
      });
    }
    verify(algorithm, key, signature, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(key, 'key');
        const s = bufferSource(signature, 'signature');
        const d = bufferSource(data, 'data');
        const p = normalize('verify', alg);
        const sig = copyBytes(s);
        const bytes = copyBytes(d);
        const c = core(k);
        checkKey(p, c, 'verify');
        return ALG[p.name].verify(p, c, sig, bytes);
      });
    }
    digest(algorithm, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const d = bufferSource(data, 'data');
        const p = normalize('digest', alg);
        return N.wcDigest(p.name, copyBytes(d));
      });
    }
    generateKey(algorithm, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('generateKey', alg);
        const result = ALG[p.name].generate(p, ext, usages);
        if (records.has(result)) {
          const c = core(result);
          if (c.type !== 'public' && c.usages.length === 0) throw syntaxErr();
        } else if (core(result.privateKey).usages.length === 0) throw syntaxErr();
        return result;
      });
    }
    deriveKey(algorithm, baseKey, derivedKeyType, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(baseKey, 'baseKey');
        const type = algorithmIdentifier(derivedKeyType);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('deriveBits', alg);
        const imp = normalize('importKey', type);
        const len = normalize('get key length', type);
        const c = core(k);
        checkKey(p, c, 'deriveKey');
        const length = ALG[len.name].keyLength(len);
        const secret = ALG[p.name].deriveBits(p, c, length);
        return importKeyOp('raw', secret, imp, ext, usages);
      });
    }
    deriveBits(algorithm, baseKey, length) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(baseKey, 'baseKey');
        const len = length === undefined || length === null ? null : enforceRange(length, 0xffffffff, 'length');
        const p = normalize('deriveBits', alg);
        const c = core(k);
        checkKey(p, c, 'deriveBits');
        return ALG[p.name].deriveBits(p, c, len);
      });
    }
    importKey(format, keyData, algorithm, extractable, keyUsages) {
      return run(() => {
        const fmt = keyFormat(format);
        const kd = keyDataArg(keyData);
        const alg = algorithmIdentifier(algorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('importKey', alg);
        let data;
        if (fmt === 'jwk') {
          if (!kd.jwk) throw new TypeError('The key data is not a JsonWebKey.');
          data = kd.jwk;
        } else {
          if (!kd.buffer) throw new TypeError(`The key data for the '${fmt}' format is not a BufferSource.`);
          data = copyBytes(kd.buffer);
        }
        return importKeyOp(fmt, data, p, ext, usages);
      });
    }
    exportKey(format, key) {
      return run(() => {
        const fmt = keyFormat(format);
        const k = cryptoKey(key, 'key');
        return exportKeyOp(fmt, core(k));
      });
    }
    wrapKey(format, key, wrappingKey, wrapAlgorithm) {
      return run(() => {
        const fmt = keyFormat(format);
        const k = cryptoKey(key, 'key');
        const wk = cryptoKey(wrappingKey, 'wrappingKey');
        const alg = algorithmIdentifier(wrapAlgorithm);
        const p = normalizeWrap('wrapKey', 'encrypt', alg);
        const wc = core(wk);
        checkKey(p, wc, 'wrapKey');
        let bytes = exportKeyOp(fmt, core(k));
        if (fmt === 'jwk') bytes = N.utf8Encode(JSON.stringify(bytes));
        return p.name === 'AES-KW' ? ALG[p.name].wrap(p, wc, bytes) : ALG[p.name].encrypt(p, wc, bytes);
      });
    }
    unwrapKey(format, wrappedKey, unwrappingKey, unwrapAlgorithm, unwrappedKeyAlgorithm, extractable, keyUsages) {
      return run(() => {
        const fmt = keyFormat(format);
        const w = bufferSource(wrappedKey, 'wrappedKey');
        const uk = cryptoKey(unwrappingKey, 'unwrappingKey');
        const alg = algorithmIdentifier(unwrapAlgorithm);
        const keyAlg = algorithmIdentifier(unwrappedKeyAlgorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalizeWrap('unwrapKey', 'decrypt', alg);
        const imp = normalize('importKey', keyAlg);
        const wrapped = copyBytes(w);
        const uc = core(uk);
        checkKey(p, uc, 'unwrapKey');
        const bytes = p.name === 'AES-KW' ? ALG[p.name].unwrap(p, uc, wrapped) : ALG[p.name].decrypt(p, uc, wrapped);
        return importKeyOp(fmt, fmt === 'jwk' ? parseJwk(bytes) : bytes, imp, ext, usages);
      });
    }
  }
  tag(SubtleCrypto, 'SubtleCrypto');
  const subtle = Object.create(SubtleCrypto.prototype);

  // ---------------------------------------------------------------- Crypto
  const INTEGER_ARRAYS = ['Int8Array', 'Uint8Array', 'Uint8ClampedArray', 'Int16Array', 'Uint16Array', 'Int32Array',
    'Uint32Array', 'BigInt64Array', 'BigUint64Array'].map((n) => G[n]).filter((C) => typeof C === 'function');
  class Crypto {
    constructor() { throw new TypeError('Illegal constructor'); }
    get subtle() { return subtle; }
    getRandomValues(array) {
      if (!ArrayBuffer.isView(array) || isShared(array.buffer)) {
        throw new TypeError("Failed to execute 'getRandomValues' on 'Crypto': parameter 1 is not of type 'ArrayBufferView'.");
      }
      if (!INTEGER_ARRAYS.some((C) => array instanceof C)) {
        const type = Object.prototype.toString.call(array).slice(8, -1);
        throw domErr('TypeMismatchError', `Failed to execute 'getRandomValues' on 'Crypto': The provided ArrayBufferView is of type '${type}', which is not an integer array type.`);
      }
      const n = array.byteLength;
      if (n > 65536) {
        throw domErr('QuotaExceededError', `Failed to execute 'getRandomValues' on 'Crypto': The ArrayBufferView's byte length (${n}) exceeds the number of bytes of entropy available via this API (65536).`);
      }
      if (n) new Uint8Array(array.buffer, array.byteOffset, n).set(new Uint8Array(N.wcRandom(n)));
      return array;
    }
    randomUUID() {
      const b = new Uint8Array(N.wcRandom(16));
      b[6] = (b[6] & 0x0f) | 0x40;
      b[8] = (b[8] & 0x3f) | 0x80;
      const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
      return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
    }
  }
  tag(Crypto, 'Crypto');
  const crypto = Object.create(Crypto.prototype);

  defineGlobal('Crypto', Crypto);
  defineGlobal('SubtleCrypto', SubtleCrypto);
  defineGlobal('CryptoKey', CryptoKey);
  defineGlobal('crypto', crypto);
})
