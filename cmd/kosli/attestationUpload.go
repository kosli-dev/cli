package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/kosli-dev/cli/internal/requests"
)

// dryRunUploadID stands in for the id a real mint would return, so a dry run
// can still show the attestation payload the id goes in.
const dryRunUploadID = "upload-id-returned-by-the-mint-request"

type uploadRequest struct {
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
	Sha256    string `json:"sha256"`
}

type uploadResponse struct {
	UploadID string            `json:"upload_id"`
	URL      string            `json:"url"`
	Method   string            `json:"method"`
	Headers  map[string]string `json:"headers"`
}

// uploadAttachment mints an upload for the file at path, sends the file to the
// landing bucket and returns the upload id the attestation attaches it by.
// The file is hashed and sent from disk, never held in memory.
func (s *attestationSubmitter) uploadAttachment(ctx context.Context, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", fmt.Errorf("failed to read attachment %s: %w", path, err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	uploadID, err := s.upload(ctx, filepath.Base(path), file, info.Size(), fmt.Sprintf("%x", hasher.Sum(nil)))
	if err != nil {
		return "", fmt.Errorf("failed to upload attachment %s: %w", path, err)
	}
	return uploadID, nil
}

// uploadBytes is uploadAttachment for evidence a command already holds in
// memory, so the bytes it hashed are the bytes the bucket receives.
func (s *attestationSubmitter) uploadBytes(ctx context.Context, evidence requests.FileBytes) (string, error) {
	uploadID, err := s.upload(ctx, evidence.Name, bytes.NewReader(evidence.Data), int64(len(evidence.Data)),
		fmt.Sprintf("%x", sha256.Sum256(evidence.Data)))
	if err != nil {
		return "", fmt.Errorf("failed to upload attachment %s: %w", evidence.Name, err)
	}
	return uploadID, nil
}

// upload mints an upload for body and sends it to the landing bucket. The
// server never carries the bytes: S3 checks them against the SHA-256 the
// mint declared.
func (s *attestationSubmitter) upload(ctx context.Context, name string, body io.ReadSeeker, size int64, sha256Hex string) (string, error) {
	mintURL, err := url.JoinPath(s.host, "api/v2/attestations", s.org, "uploads")
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(&requests.RequestParams{
		Context: ctx,
		Method:  http.MethodPost,
		URL:     mintURL,
		Payload: uploadRequest{
			Filename:  name,
			SizeBytes: size,
			Sha256:    sha256Hex,
		},
		DryRun: s.dryRun,
		Token:  s.token,
	})
	if err != nil {
		return "", err
	}
	if s.dryRun {
		return dryRunUploadID, nil
	}
	var minted uploadResponse
	if err := json.Unmarshal([]byte(resp.Body), &minted); err != nil {
		return "", fmt.Errorf("failed to parse the upload response: %w", err)
	}
	// An empty id would be dropped from the attestation by omitempty, and the
	// attestation recorded without its evidence and without a word.
	if minted.UploadID == "" || minted.URL == "" || minted.Method == "" {
		return "", fmt.Errorf("the upload response is missing upload_id, url or method")
	}

	s.logger.Debug("uploading %s (%d bytes) to %s", name, size, requests.RedactSecurityToken(minted.URL))
	err = s.client.Upload(&requests.UploadParams{
		Context: ctx,
		Method:  minted.Method,
		URL:     minted.URL,
		Headers: minted.Headers,
		Body:    body,
		Size:    size,
	})
	if err != nil {
		return "", err
	}
	return minted.UploadID, nil
}
