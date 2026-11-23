package schemas_test

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/schemas"
)

func ExampleEnvelopeDigest() {
	raw := []byte(`{"schema_version":1,"skills":[]}`)
	digest, err := schemas.EnvelopeDigest(raw, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(digest)
	// Output: 1496eebce47472c5308b7739d910b5de66290fd18947586cd5bf2f5e11e12150
}
