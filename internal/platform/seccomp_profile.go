package platform

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"os"

	"github.com/dostark/exaix-go/internal/leaf"
)

const seccompProfileMode = 0o444

// SeccompProfileName is the file name of the embedded worker seccomp profile below one attempt root.
const SeccompProfileName = "seccomp.json"

//go:embed seccomp_worker.json
var seccompWorkerProfile []byte

// SeccompProfileBytes returns a copy of the embedded worker seccomp allowlist.
func SeccompProfileBytes() []byte { return append([]byte(nil), seccompWorkerProfile...) }

// SeccompProfileSHA256 returns the digest of the embedded worker seccomp allowlist.
func SeccompProfileSHA256() leaf.Digest {
	sum := sha256.Sum256(seccompWorkerProfile)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

// WriteSeccompProfile writes the embedded allowlist as seccomp.json in root with mode 0444.
func WriteSeccompProfile(root *os.Root) (leaf.Digest, error) {
	file, err := root.OpenFile(SeccompProfileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, seccompProfileMode)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(seccompWorkerProfile)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return "", errors.New("seccomp profile write failed")
	}
	if chmodErr := root.Chmod(SeccompProfileName, seccompProfileMode); chmodErr != nil {
		return "", chmodErr
	}
	info, infoErr := root.Lstat(SeccompProfileName)
	if infoErr != nil || !info.Mode().IsRegular() || info.Mode().Perm() != seccompProfileMode {
		return "", errors.New("seccomp profile mode invalid")
	}
	return SeccompProfileSHA256(), nil
}
