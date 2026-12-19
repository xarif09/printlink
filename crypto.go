package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
)

var b64 = base64.StdEncoding

// Keys of this device
type Keys struct {
	BoxPriv  []byte `json:"box_priv"`
	SignPriv []byte `json:"sign_priv"`
}

func newKeys() Keys {
	bp, _ := ecdh.X25519().GenerateKey(rand.Reader)
	_, sp, _ := ed25519.GenerateKey(rand.Reader)
	return Keys{BoxPriv: bp.Bytes(), SignPriv: sp}
}

func (k Keys) BoxPub() string {
	p, _ := ecdh.X25519().NewPrivateKey(k.BoxPriv)
	return b64.EncodeToString(p.PublicKey().Bytes())
}
func (k Keys) SignPub() string {
	return b64.EncodeToString(ed25519.PrivateKey(k.SignPriv).Public().(ed25519.PublicKey))
}
func (k Keys) Sign(data []byte) string {
	return b64.EncodeToString(ed25519.Sign(ed25519.PrivateKey(k.SignPriv), data))
}

func verify(pubB64 string, data []byte, sigB64 string) bool {
	pub, err := b64.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := b64.DecodeString(sigB64)
	if err != nil {
		return false
	}
	return ed25519.Verify(pub, data, sig)
}

// Signed envelope used for group.json and devices/*.json
type Signed struct {
	Payload json.RawMessage `json:"payload"`
	Sig     string          `json:"sig"`
}

func sealJSON(k Keys, v any) ([]byte, error) {
	p, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Signed{Payload: p, Sig: k.Sign(p)})
}

func openJSON(data []byte, signPub string, v any) error {
	var s Signed
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if !verify(signPub, s.Payload, s.Sig) {
		return errors.New("ลายเซ็นไม่ถูกต้อง")
	}
	return json.Unmarshal(s.Payload, v)
}

func aeadKey(shared, salt []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, shared, salt, "printlink-job-v1", 32)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Job file format: [4 bytes header len][header json][ciphertext]
type JobHeader struct {
	From  string `json:"from"`
	Eph   string `json:"eph"`
	Nonce string `json:"nonce"`
	Sig   string `json:"sig"` // signature of sender over ciphertext
}

// encryptJob encrypts plain for the host's box key and signs it.
func encryptJob(k Keys, fromID, hostBoxPub string, plain []byte) ([]byte, error) {
	hp, err := b64.DecodeString(hostBoxPub)
	if err != nil {
		return nil, err
	}
	hostPub, err := ecdh.X25519().NewPublicKey(hp)
	if err != nil {
		return nil, err
	}
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	shared, err := eph.ECDH(hostPub)
	if err != nil {
		return nil, err
	}
	a, err := aeadKey(shared, eph.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	ct := a.Seal(nil, nonce, plain, []byte(fromID))
	h := JobHeader{From: fromID, Eph: b64.EncodeToString(eph.PublicKey().Bytes()),
		Nonce: b64.EncodeToString(nonce), Sig: k.Sign(ct)}
	hj, _ := json.Marshal(h)
	out := make([]byte, 4, 4+len(hj)+len(ct))
	binary.BigEndian.PutUint32(out, uint32(len(hj)))
	out = append(out, hj...)
	return append(out, ct...), nil
}

func parseJob(data []byte) (JobHeader, []byte, error) {
	var h JobHeader
	if len(data) < 4 {
		return h, nil, errors.New("ไฟล์งานเสีย")
	}
	n := binary.BigEndian.Uint32(data)
	if int(n) > len(data)-4 {
		return h, nil, errors.New("ไฟล์งานเสีย")
	}
	if err := json.Unmarshal(data[4:4+n], &h); err != nil {
		return h, nil, err
	}
	return h, data[4+n:], nil
}

func decryptJob(k Keys, h JobHeader, ct []byte) ([]byte, error) {
	priv, err := ecdh.X25519().NewPrivateKey(k.BoxPriv)
	if err != nil {
		return nil, err
	}
	ep, err := b64.DecodeString(h.Eph)
	if err != nil {
		return nil, err
	}
	ePub, err := ecdh.X25519().NewPublicKey(ep)
	if err != nil {
		return nil, err
	}
	shared, err := priv.ECDH(ePub)
	if err != nil {
		return nil, err
	}
	a, err := aeadKey(shared, ep)
	if err != nil {
		return nil, err
	}
	nonce, err := b64.DecodeString(h.Nonce)
	if err != nil {
		return nil, err
	}
	return a.Open(nil, nonce, ct, []byte(h.From))
}

func randID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	const al = "abcdefghjkmnpqrstuvwxyz23456789"
	for i := range b {
		b[i] = al[int(b[i])%len(al)]
	}
	return string(b)
}
