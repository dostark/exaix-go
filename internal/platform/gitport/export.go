package gitport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // Git object IDs use SHA-1 for sha1 repositories.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"strconv"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

// ReadBlobs streams the blobs of oids to visit through one Git process, in request order.
// It checks each header against the requested object ID and verifies the Go-computed object ID of each blob.
// A blob ID error reaches visit through its content function. After an error the caller must discard
// everything that visit received.
func (p *Port) ReadBlobs(ctx context.Context, oids []l0.GitOID, visit broker.BlobVisitor) error {
	if visit == nil || p == nil || p.runner == nil || len(oids) > l0.TreeEntryCap {
		return errGitOperation
	}
	format, err := p.ObjectFormat(ctx)
	if err != nil {
		return err
	}
	var stdin bytes.Buffer
	for _, oid := range oids {
		if _, err = parseBlobOID(format, oid); err != nil {
			return err
		}
		stdin.WriteString(string(oid))
		stdin.WriteByte('\n')
	}
	if len(oids) == 0 {
		return nil
	}
	request := p.runArgs(catFileBatchArgs(p.gitDir), blobBatchOutputLimit(len(oids)))
	request.Timeout = gitBlobBatchTimeout
	streamCtx, cancel := context.WithCancel(ctx)
	stdout, sink := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, runErr := p.runner.RunStream(streamCtx, hostexec.StreamRequest{
			ProcessRequest: request,
			Stdin:          bytes.NewReader(stdin.Bytes()),
			MaxStdinBytes:  int64(stdin.Len()),
			OnStdout: func(chunk []byte) error {
				_, writeErr := sink.Write(chunk)
				return writeErr
			},
		})
		_ = sink.CloseWithError(blobBatchResult(raw, runErr))
	}()
	// The process stops before this call returns, also when visit fails.
	defer func() {
		cancel()
		_ = stdout.Close()
		<-done
	}()
	reader := &blobBatchReader{
		format: format, source: bufio.NewReaderSize(stdout, blobBatchBufferBytes),
		chunk: make([]byte, blobBatchBufferBytes),
	}
	return reader.readAll(oids, visit)
}

func parseBlobOID(format l0.GitObjectFormat, oid l0.GitOID) (l0.GitOID, error) {
	parsed, err := l0.ParseGitOID(format, string(oid))
	if err != nil || parsed == l0.ZeroGitOID(format) {
		return "", errGitOperation
	}
	return parsed, nil
}

// blobBatchOutputLimit bounds the contents by the tree byte cap and adds one header and one newline for each blob.
func blobBatchOutputLimit(blobs int) int {
	return int(l0.TreeBytesCap) + blobs*(MaxCatFileHeaderBytes+1)
}

// blobBatchResult maps the end of the Git process to the error that follows its last output byte.
func blobBatchResult(raw l1.RawProcessOutput, runErr error) error {
	switch {
	case runErr != nil:
		return blobStreamError(runErr)
	case raw.ExitCode != 0:
		return errGitOperation
	default:
		return nil
	}
}

func blobStreamError(err error) error {
	if errorsIsContext(err) {
		return err
	}
	return errGitOperation
}

// blobBatchReader parses the output of one cat-file --batch process.
type blobBatchReader struct {
	format l0.GitObjectFormat
	source *bufio.Reader
	chunk  []byte
	// failure keeps the first stream error, so a visitor cannot hide it.
	failure error
}

func (r *blobBatchReader) readAll(oids []l0.GitOID, visit broker.BlobVisitor) error {
	for index, oid := range oids {
		size, err := r.readHeader(oid)
		if err != nil {
			return err
		}
		visitErr := visit(index, size, func(write func([]byte) error) error {
			return r.readContent(oid, size, write)
		})
		if r.failure != nil {
			return r.failure
		}
		if visitErr != nil {
			return visitErr
		}
	}
	// The process must end with success and without extra output. Content that a visitor did not read,
	// or read twice, also fails here or at the next header.
	switch _, err := r.source.ReadByte(); {
	case err == nil:
		return errGitOperation
	case errors.Is(err, io.EOF):
		return nil
	default:
		return blobStreamError(err)
	}
}

// readHeader reads "<oid> blob <size>" and accepts only the canonical form for the requested object ID.
func (r *blobBatchReader) readHeader(oid l0.GitOID) (int64, error) {
	line, err := r.source.ReadSlice('\n')
	if err != nil {
		return 0, blobStreamError(err)
	}
	if len(line) > MaxCatFileHeaderBytes {
		return 0, errGitOperation
	}
	rawSize, found := bytes.CutPrefix(line[:len(line)-1], []byte(string(oid)+" "+gitBlobKind+" "))
	if !found {
		return 0, errGitOperation
	}
	size, err := strconv.ParseInt(string(rawSize), 10, 64)
	if err != nil || size < 0 || size > l0.TreeBytesCap || strconv.FormatInt(size, 10) != string(rawSize) {
		return 0, errGitOperation
	}
	return size, nil
}

func (r *blobBatchReader) readContent(oid l0.GitOID, size int64, write func([]byte) error) error {
	hasher, err := newBlobHasher(r.format, size)
	if err != nil {
		return r.fail(err)
	}
	for remaining := size; remaining > 0; {
		n, readErr := r.source.Read(r.chunk[:min(remaining, int64(len(r.chunk)))])
		if n > 0 {
			_, _ = hasher.Write(r.chunk[:n])
			if writeErr := write(r.chunk[:n]); writeErr != nil {
				return writeErr
			}
			remaining -= int64(n)
		}
		if readErr != nil {
			return r.fail(blobStreamError(readErr))
		}
	}
	end, err := r.source.ReadByte()
	if err != nil {
		return r.fail(blobStreamError(err))
	}
	if end != '\n' || hex.EncodeToString(hasher.Sum(nil)) != string(oid) {
		return r.fail(errGitOperation)
	}
	return nil
}

func (r *blobBatchReader) fail(err error) error {
	r.failure = err
	return err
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
