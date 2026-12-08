package deploy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// rclone keeps the passwords of a crypt remote "obscured". That is not
// protection, the key is published in rclone's source; it only keeps a
// password from being read over a shoulder. A crypt remote refuses a plain one.
var obscureKey = []byte{
	0x9c, 0x93, 0x5b, 0x48, 0x73, 0x0a, 0x55, 0x4d,
	0x6b, 0xfd, 0x7c, 0x63, 0xc8, 0x86, 0xa9, 0x2b,
	0xd3, 0x90, 0x19, 0x8e, 0xb8, 0x12, 0x8a, 0xfb,
	0xf4, 0xde, 0x16, 0x2b, 0x8b, 0x95, 0xf6, 0x38,
}

// obscure encodes a password the way `rclone obscure` does.
func obscure(plain string) (string, error) {
	block, err := aes.NewCipher(obscureKey)
	if err != nil {
		return "", err
	}
	buf := make([]byte, aes.BlockSize+len(plain))
	// rclone picks a random IV. Deriving it keeps the secret the same on
	// every render, so a deploy does not rewrite it. The key stream was never
	// secret, so nothing is lost.
	sum := sha256.Sum256([]byte("minikloud/obscure/" + plain))
	iv := buf[:aes.BlockSize]
	copy(iv, sum[:])
	cipher.NewCTR(block, iv).XORKeyStream(buf[aes.BlockSize:], []byte(plain))
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// reveal is the inverse of obscure; used by the tests.
func reveal(s string) (string, error) {
	buf, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	if len(buf) < aes.BlockSize {
		return "", errors.New("obscured password is too short")
	}
	block, err := aes.NewCipher(obscureKey)
	if err != nil {
		return "", err
	}
	out := make([]byte, len(buf)-aes.BlockSize)
	cipher.NewCTR(block, buf[:aes.BlockSize]).XORKeyStream(out, buf[aes.BlockSize:])
	return string(out), nil
}
