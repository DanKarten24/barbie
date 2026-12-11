package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
)

type specBundle struct {
	FormatVersion int               `json:"format_version"`
	Sources       map[string]string `json:"sources"`
	SHA256        string            `json:"sha256,omitempty"`
}

// Loaded once at startup and shared read-only by all turns.
var activeSpecBundle *specBundle

func loadSpecBundle(path string) (*specBundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var bundle specBundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		return nil, err
	}
	if bundle.FormatVersion != 1 || len(bundle.Sources) == 0 {
		return nil, errors.New("unsupported or empty spec bundle")
	}
	digest := bundle.SHA256
	bundle.SHA256 = ""
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(bundle); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(bytes.TrimSuffix(canonical.Bytes(), []byte("\n")))
	if digest != hex.EncodeToString(sum[:]) {
		return nil, errors.New("spec bundle checksum mismatch")
	}
	bundle.SHA256 = digest
	return &bundle, nil
}

