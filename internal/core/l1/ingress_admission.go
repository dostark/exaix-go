package l1

import (
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// IngressAdmissionState is the strict payload of one committed factory.ingress.admitted row.
// RequestFile carries the journal target file name and is not part of the stored payload.
type IngressAdmissionState struct {
	IngressKey  leaf.Digest    `json:"ingress_key"`
	RunID       leaf.RunID     `json:"run_id"`
	RequestID   leaf.RequestID `json:"request_id"`
	FileSHA256  leaf.Digest    `json:"file_sha256"`
	RequestFile string         `json:"-"`
}

type ingressAdmissionPayload struct {
	IngressKey leaf.Digest    `json:"ingress_key"`
	RunID      leaf.RunID     `json:"run_id"`
	RequestID  leaf.RequestID `json:"request_id"`
	FileSHA256 leaf.Digest    `json:"file_sha256"`
}

// DecodeIngressAdmissionState decodes one ingress admission payload under limits and strict keys.
func DecodeIngressAdmissionState(raw []byte, limits schemas.Limits) (IngressAdmissionState, error) {
	var payload ingressAdmissionPayload
	if err := schemas.DecodeJSONStruct(raw, &payload, limits, true); err != nil {
		return IngressAdmissionState{}, err
	}
	if _, err := leaf.ParseDigest(string(payload.IngressKey)); err != nil {
		return IngressAdmissionState{}, invalidDecodedField("ingress_key")
	}
	if _, err := leaf.ParseRunID(string(payload.RunID)); err != nil {
		return IngressAdmissionState{}, invalidDecodedField("run_id")
	}
	if _, err := leaf.ParseRequestID(string(payload.RequestID)); err != nil {
		return IngressAdmissionState{}, invalidDecodedField("request_id")
	}
	if _, err := leaf.ParseDigest(string(payload.FileSHA256)); err != nil {
		return IngressAdmissionState{}, invalidDecodedField("file_sha256")
	}
	return IngressAdmissionState{
		IngressKey: payload.IngressKey, RunID: payload.RunID, RequestID: payload.RequestID,
		FileSHA256: payload.FileSHA256,
	}, nil
}
