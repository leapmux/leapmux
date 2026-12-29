package id

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"

	gonanoid "github.com/matoous/go-nanoid/v2"
)

// GeneratedLength is the length of every generated credential identity or secret.
const GeneratedLength = 48

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// IsGenerated checks the format shared by the Hub, Workers and browser.
func IsGenerated(value string) bool {
	if len(value) != GeneratedLength {
		return false
	}
	for i := range len(value) {
		if strings.IndexByte(alphabet, value[i]) < 0 {
			return false
		}
	}
	return true
}

// Generate returns a 48-character nanoid using an alphanumeric alphabet (A-Za-z0-9).
func Generate() string {
	id, err := gonanoid.Generate(alphabet, GeneratedLength)
	if err != nil {
		panic(fmt.Sprintf("generate nanoid: %v", err))
	}
	return id
}

// Derive returns the ID that parts always give in a domain, such as the name of a command. Two
// different lists of parts never give the same input to the hash, because each part carries its
// length: no separator is safe when a part is free text.
func Derive(domain string, parts ...string) string {
	hash := sha256.New()
	_, _ = io.WriteString(hash, domain)
	for _, part := range parts {
		_, _ = io.WriteString(hash, ":"+strconv.Itoa(len(part))+":"+part)
	}
	// Hex stays inside the letters and digits that every ID uses, and the length of a generated
	// ID keeps it a full ID for a resolver.
	return hex.EncodeToString(hash.Sum(nil))[:GeneratedLength]
}

// shortAlphabet is the character set of Short: lowercase letters and digits,
// which every consumer of a short id can carry without escaping.
const shortAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// shortLength is the length of a Short id.
const shortLength = 13

// Short returns a 13-character id of lowercase letters and digits.
//
// It is for a value that must be unique within the traffic of one process: a
// request id on a child process's stdin, or a delimiter in a child process's
// output. It is NOT for a value that must be unguessable; use Generate for that,
// which reads a cryptographic source.
func Short() string {
	b := make([]byte, shortLength)
	for i := range b {
		b[i] = shortAlphabet[rand.IntN(len(shortAlphabet))]
	}
	return string(b)
}
