package sshx

import (
	"crypto/sha256"
	"encoding/base64"
)

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

func base64Raw(b []byte) string {
	return base64.RawStdEncoding.EncodeToString(b)
}
