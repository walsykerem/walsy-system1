package app

// A01: the checked-in digest is the identity record for the shipped binary.
// Existing tests pin sha256 and size; gitoid and hash_bytes are unchecked, so
// a stale gitoid silently misidentifies the artifact in every claim that cites it.

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestA01DigestGitoidMatchesBinary(t *testing.T) {
	raw, err := os.ReadFile(simShippedBinary(t))
	if err != nil {
		t.Fatalf("read shipped binary: %v", err)
	}
	b, err := os.ReadFile(simMachODigest())
	if err != nil {
		t.Fatalf("read digest: %v", err)
	}
	var d struct {
		ContractVersion int `json:"contract_version"`
		Target          struct {
			HashBytes int64  `json:"hash_bytes"`
			HashScope string `json:"hash_scope"`
			GitOID    string `json:"gitoid"`
		} `json:"target"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("parse digest: %v", err)
	}
	if d.ContractVersion != 1 || d.Target.HashScope != "whole-file" {
		t.Fatalf("digest identity metadata: contract_version=%d hash_scope=%q", d.ContractVersion, d.Target.HashScope)
	}
	if d.Target.HashBytes != int64(len(raw)) {
		t.Fatalf("digest hash_bytes=%d, binary size=%d", d.Target.HashBytes, len(raw))
	}
	header := fmt.Sprintf("blob %d\x00", len(raw))
	sum := sha1.Sum(append([]byte(header), raw...))
	want := "gitoid:blob:sha1:" + hex.EncodeToString(sum[:])
	if d.Target.GitOID != want {
		t.Fatalf("digest gitoid=%q, computed=%q", d.Target.GitOID, want)
	}
}
