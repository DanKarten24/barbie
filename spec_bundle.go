package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"gopkg.in/yaml.v3"
)

const routerExpectedAnswerRuleID = "router.runtime_contract.validation.message_relation_check.expected_answer_rule"

type specBundle struct {
	routerExpectedAnswerRule string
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
	var router struct {
		RuntimeContract struct {
			Validation struct {
				MessageRelationCheck struct {
					ExpectedAnswerRule string `yaml:"expected_answer_rule"`
				} `yaml:"message_relation_check"`
			} `yaml:"validation"`
		} `yaml:"runtime_contract"`
	}
	if err := yaml.Unmarshal([]byte(bundle.Sources["specs/core/router.yaml"]), &router); err != nil {
		return nil, errors.New("invalid Router spec")
	}
	bundle.routerExpectedAnswerRule = router.RuntimeContract.Validation.MessageRelationCheck.ExpectedAnswerRule
	if bundle.routerExpectedAnswerRule == "" {
		return nil, errors.New("missing " + routerExpectedAnswerRuleID)
	}
	bundle.SHA256 = digest
	return &bundle, nil
}

