package gitport

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

// ReadBlob streams one blob through the callback and verifies its Go-computed Git object ID.
// The size parameter is the largest accepted blob size; zero or negative values use TreeBytesCap.
func (p *Port) ReadBlob(ctx context.Context, oid l0.GitOID, size int64, write func([]byte) error) error {
	if write == nil || p == nil || p.runner == nil {
		return errGitOperation
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return err
	}
	parsed, err := parseBlobOID(format, oid)
	if err != nil {
		return err
	}
	reader := &blobStreamReader{
		format: format, oid: parsed, maxSize: effectiveBlobSizeLimit(size), write: write,
	}
	streamReq := hostexec.StreamRequest{
		ProcessRequest: p.runArgs(catFileBatchArgs(p.gitDir), blobStreamOutputLimit()),
		Stdin:          strings.NewReader(string(oid) + "\x00"),
		MaxStdinBytes:  int64(len(oid) + 1),
		OnStdout:       reader.consume,
	}
	raw, runErr := p.runner.RunStream(ctx, streamReq)
	return finishBlobStream(reader, raw, runErr)
}

func parseBlobOID(format l0.GitObjectFormat, oid l0.GitOID) (l0.GitOID, error) {
	parsed, err := l0.ParseGitOID(format, string(oid))
	if err != nil || parsed == l0.ZeroGitOID(format) {
		return "", errGitOperation
	}
	return parsed, nil
}

func effectiveBlobSizeLimit(size int64) int64 {
	if size <= 0 || size > l0.TreeBytesCap {
		return l0.TreeBytesCap
	}
	return size
}

func blobStreamOutputLimit() int {
	limit := l0.TreeBytesCap + MaxCatFileHeaderBytes + catFileTrailerBytes
	if limit > maxStreamOutputSize {
		return maxStreamOutputSize
	}
	return int(limit)
}

func finishBlobStream(
	reader *blobStreamReader, raw l1.RawProcessOutput, runErr error,
) error {
	if reader.writeErr != nil {
		return reader.writeErr
	}
	if reader.failure != nil {
		return reader.failure
	}
	if runErr != nil {
		if errorsIsContext(runErr) {
			return runErr
		}
		return errGitOperation
	}
	if raw.ExitCode != 0 || !reader.done {
		return errGitOperation
	}
	return nil
}

type blobStreamReader struct {
	format     l0.GitObjectFormat
	oid        l0.GitOID
	maxSize    int64
	write      func([]byte) error
	header     []byte
	headerDone bool
	remaining  int64
	hasher     hash.Hash
	trailing   bool
	done       bool
	writeErr   error
	failure    error
}

func (r *blobStreamReader) consume(chunk []byte) error {
	for len(chunk) > 0 {
		var err error
		switch {
		case !r.headerDone:
			chunk, err = r.consumeHeader(chunk)
		case r.remaining > 0:
			chunk, err = r.consumeContent(chunk)
		case !r.trailing:
			chunk, err = r.consumeTrailer(chunk)
		default:
			return r.fail(errGitOperation)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *blobStreamReader) consumeHeader(chunk []byte) ([]byte, error) {
	before, after, found := bytes.Cut(chunk, []byte{0})
	if !found {
		if len(r.header)+len(chunk) > MaxCatFileHeaderBytes {
			return nil, r.fail(errGitOperation)
		}
		r.header = append(r.header, chunk...)
		return nil, nil
	}
	r.header = append(r.header, before...)
	if err := r.startBlob(); err != nil {
		return nil, err
	}
	r.headerDone = true
	return after, nil
}

func (r *blobStreamReader) consumeContent(chunk []byte) ([]byte, error) {
	take := len(chunk)
	if int64(take) > r.remaining {
		take = int(r.remaining)
	}
	part := chunk[:take]
	if err := r.write(part); err != nil {
		r.writeErr = err
		return nil, err
	}
	_, _ = r.hasher.Write(part)
	r.remaining -= int64(take)
	return chunk[take:], nil
}

func (r *blobStreamReader) consumeTrailer(chunk []byte) ([]byte, error) {
	if chunk[0] != 0 {
		return nil, r.fail(errGitOperation)
	}
	r.trailing = true
	if hex.EncodeToString(r.hasher.Sum(nil)) != string(r.oid) {
		return nil, r.fail(errGitOperation)
	}
	r.done = true
	if len(chunk) > 1 {
		return nil, r.fail(errGitOperation)
	}
	return chunk[1:], nil
}

func (r *blobStreamReader) fail(err error) error {
	r.failure = err
	return err
}

func (r *blobStreamReader) startBlob() error {
	fields := strings.Fields(string(r.header))
	if len(fields) != gitBlobHeaderFields || fields[0] != string(r.oid) ||
		fields[1] != gitBlobKind {
		return r.fail(errGitOperation)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 || size > r.maxSize {
		return r.fail(errGitOperation)
	}
	hasher, err := newBlobHasher(r.format, size)
	if err != nil {
		return r.fail(err)
	}
	r.hasher = hasher
	r.remaining = size
	return nil
}

func newBlobHasher(format l0.GitObjectFormat, size int64) (hash.Hash, error) {
	var hasher hash.Hash
	switch format {
	case l0.GitObjectFormatSHA1:
		hasher = sha1.New() //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	case l0.GitObjectFormatSHA256:
		hasher = sha256.New()
	default:
		return nil, errGitOperation
	}
	_, _ = hasher.Write([]byte(gitBlobKind + " " + strconv.FormatInt(size, 10) + "\x00"))
	return hasher, nil
}
