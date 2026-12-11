package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventRequestClarificationRefused records a refused request.clarify answer submission.
	EventRequestClarificationRefused = "request.clarification.refused"
	// MaxClarificationAnswerBytes bounds the text of one clarification answer.
	MaxClarificationAnswerBytes = 2048

	maxClarifyAnswers               = l0.MaxClarificationQuestions
	maxClarifyQuestionIDBytes       = 16
	worstJSONEscape                 = 6
	responseJSONEscape              = 2
	maxClarifyQuestionEnvelopeBytes = 64
	clarifyEnvelopeBytes            = 1 << 10
	// MaxClarifyFrameBytes bounds one request.clarify frame: five maximal answers, every byte a \u00XX escape,
	// plus the envelope.
	MaxClarifyFrameBytes = maxClarifyAnswers*(MaxClarificationAnswerBytes+maxClarifyQuestionIDBytes)*worstJSONEscape +
		clarifyEnvelopeBytes
	// MaxClarifyResponseBytes bounds one request.clarify response: five maximal questions plus the envelope.
	// Questions carry no control character, so EncodeControlResponse at most doubles their bytes.
	MaxClarifyResponseBytes = maxClarifyAnswers*(l0.MaxClarificationQuestionBytes*responseJSONEscape+
		maxClarifyQuestionEnvelopeBytes) + clarifyEnvelopeBytes

	recordClarifyRefused            = "request.clarify.refused"
	clarifyReasonRequestIDInvalid   = "request_id_invalid"
	clarifyReasonPeerRefused        = "peer_refused"
	clarifyReasonNotHeld            = "not_held"
	clarifyReasonStaleRound         = "stale_round"
	clarifyReasonUnknownQuestion    = "unknown_question"
	clarifyReasonAnswerInvalid      = "answer_invalid"
	clarifyReasonRequestTooLarge    = "request_too_large"
	clarifyReasonRequestMissing     = "request_missing"
	clarifyReasonRequestUnwritable  = "request_unwritable"
	clarifyReasonJournalUnavailable = "journal_unavailable"
	clarificationHeading            = "## Clarification round "
	fieldRound                      = "round"
)

var (
	// ErrRequestFileChanged reports a request file whose digest no longer equals the held digest.
	ErrRequestFileChanged = errors.New("request_file_changed")
	// ErrRequestWriteFailed reports a replacement that could not write the request file.
	ErrRequestWriteFailed = errors.New("request_write_failed")
)

// RequestFileReplacer replaces one request file when its digest still equals expected.
type RequestFileReplacer interface {
	ReplaceRequestFile(ctx context.Context, name string, data []byte, expected leaf.Digest) error
}

// clarifyRefusalRecord is the payload of a request.clarification.refused row.
type clarifyRefusalRecord struct {
	RequestID  leaf.RequestID `json:"request_id,omitempty"`
	FileSHA256 leaf.Digest    `json:"file_sha256,omitempty"`
	Round      int            `json:"round,omitempty"`
	Reason     string         `json:"reason"`
}

// clarifyDecision is the checked answer submission of one held revision, or its refusal.
type clarifyDecision struct {
	refusal clarifyRefusalRecord
	traceID string
	content []byte
	held    leaf.Digest
	round   int
}

// Clarify lists the open questions of a held request, or appends the answers to the request file.
// The answered row and the file replacement share one journal write transaction.
func (c *RunController) Clarify(ctx context.Context, req ControlRequest) ControlResponse {
	if c.cfg.Replacer == nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}
	}
	listing := len(req.Answers) == 0
	id, valid := clarifyRequestID(req.RequestID)
	if req.Peer.UID != c.cfg.OwnerUID {
		return c.refuseClarify(ctx, listing, clarifyTrace(id), clarifyRefusalRecord{
			RequestID: id, Reason: clarifyReasonPeerRefused,
		})
	}
	if !valid {
		return c.refuseClarify(ctx, listing, ControlOpRequestClarify, clarifyRefusalRecord{
			Reason: clarifyReasonRequestIDInvalid,
		})
	}
	if listing {
		return c.listClarification(ctx, id)
	}
	return c.answerClarification(ctx, id, req.Answers)
}

// clarifyRequestID accepts a request ID that names one request file in the requests root.
func clarifyRequestID(raw string) (leaf.RequestID, bool) {
	id, err := leaf.ParseRequestID(raw)
	if err != nil || !ValidRequestFileName(raw+requestFileSuffix) {
		return "", false
	}
	return id, true
}

func clarifyTrace(id leaf.RequestID) string {
	if id == "" {
		return ControlOpRequestClarify
	}
	return string(id)
}

func openRound(state l1.RequestClarificationState) bool {
	return state.Outcome == l1.ClarificationHeld && state.Round == state.AnsweredRounds+1
}

func (c *RunController) listClarification(ctx context.Context, id leaf.RequestID) ControlResponse {
	_, trace, found := c.readRequestTrace(ctx, string(id)+requestFileSuffix)
	if !found {
		return c.refuseClarify(ctx, true, string(id), clarifyRefusalRecord{
			RequestID: id, Reason: clarifyReasonRequestMissing,
		})
	}
	var state l1.RequestClarificationState
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		var readErr error
		state, readErr = tx.RequestClarification(id, trace)
		return readErr
	})
	if err != nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: clarifyReasonJournalUnavailable}
	}
	if !openRound(state) {
		return c.refuseClarify(ctx, true, string(id), clarifyRefusalRecord{RequestID: id, Reason: clarifyReasonNotHeld})
	}
	questions := make([]ClarifyQuestion, 0, len(state.Questions))
	for _, question := range state.Questions {
		questions = append(questions, ClarifyQuestion{
			ID: question.ID, Text: question.Text, Severity: string(question.Severity),
		})
	}
	return ControlResponse{Version: ControlProtocolVersion, OK: true, Round: state.Round, Questions: questions}
}

func (c *RunController) answerClarification(
	ctx context.Context, id leaf.RequestID, answers []ClarifyAnswer,
) ControlResponse {
	name := string(id) + requestFileSuffix
	var decision clarifyDecision
	var replaceErr error
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		var decideErr error
		decision, decideErr = c.decideAnswer(ctx, tx, id, name, answers)
		if decideErr != nil {
			return decideErr
		}
		if decision.refusal.Reason != "" {
			return c.appendClarifyRefusal(tx, decision.traceID, decision.refusal)
		}
		row, rowErr := c.row(decision.traceID, l1.ActionRequestClarificationAnswered, name,
			l1.RequestClarificationRecord{RequestID: id, FileSHA256: decision.held, Round: decision.round})
		if rowErr != nil {
			return rowErr
		}
		if appendErr := tx.AppendInputs([]l1.JournalInput{row}); appendErr != nil {
			return appendErr
		}
		replaceErr = c.cfg.Replacer.ReplaceRequestFile(ctx, name, decision.content, decision.held)
		return replaceErr
	})
	if replaceErr != nil {
		refusal := clarifyRefusalRecord{
			RequestID: id, FileSHA256: decision.held, Round: decision.round, Reason: clarifyReasonRequestMissing,
		}
		switch {
		case errors.Is(replaceErr, ErrRequestFileChanged):
			refusal.Reason = clarifyReasonStaleRound
		case errors.Is(replaceErr, ErrRequestWriteFailed):
			refusal.Reason = clarifyReasonRequestUnwritable
		}
		return c.refuseClarify(ctx, false, decision.traceID, refusal)
	}
	if err != nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: clarifyReasonJournalUnavailable}
	}
	if decision.refusal.Reason != "" {
		c.logClarifyRefused(decision.refusal)
		return ControlResponse{Version: ControlProtocolVersion, Reason: decision.refusal.Reason}
	}
	return ControlResponse{Version: ControlProtocolVersion, OK: true, Round: decision.round}
}

// decideAnswer reads the request file and the held state of its trace, then checks the answers in the
// documented order.
func (c *RunController) decideAnswer(
	ctx context.Context, tx l1.JournalTx, id leaf.RequestID, name string, answers []ClarifyAnswer,
) (clarifyDecision, error) {
	decision := clarifyDecision{traceID: string(id), refusal: clarifyRefusalRecord{RequestID: id}}
	raw, trace, found := c.readRequestTrace(ctx, name)
	if !found {
		decision.refusal.Reason = clarifyReasonRequestMissing
		return decision, nil
	}
	decision.traceID = string(trace)
	state, err := tx.RequestClarification(id, trace)
	if err != nil {
		return clarifyDecision{}, err
	}
	if state.Outcome != l1.ClarificationHeld {
		decision.refusal.Reason = clarifyReasonNotHeld
		return decision, nil
	}
	decision.held, decision.round = state.Digest, state.Round
	decision.refusal.FileSHA256, decision.refusal.Round = state.Digest, state.Round
	if reason := checkAnswers(state, answers); reason != "" {
		decision.refusal.Reason = reason
		return decision, nil
	}
	sum := sha256.Sum256(raw)
	if leaf.Digest(hex.EncodeToString(sum[:])) != state.Digest {
		decision.refusal.Reason = clarifyReasonStaleRound
		return decision, nil
	}
	decision.content = appendAnswers(raw, state.Round, answers)
	if len(decision.content) > schemas.MaxDocumentBytes {
		decision.refusal.Reason = clarifyReasonRequestTooLarge
		return decision, nil
	}
	decision.refusal.Reason = ""
	return decision, nil
}

// readRequestTrace reads the request file and the run ID of its trace. Any read failure means that the
// held regular file is gone; a file that does not parse or names no valid trace has no clarification state.
func (c *RunController) readRequestTrace(
	ctx context.Context, name string,
) (raw []byte, trace leaf.RunID, found bool) {
	raw, err := c.cfg.Files.ReadRequestFile(ctx, name)
	if err != nil {
		return nil, "", false
	}
	parsed, err := l0.ParseRequestFile(string(raw))
	if err != nil {
		return nil, "", false
	}
	trace, err = l0.AdmittedRunID(parsed.Frontmatter.TraceID)
	return raw, trace, err == nil
}

// checkAnswers checks the question IDs, then the active round, then the answer bounds.
func checkAnswers(state l1.RequestClarificationState, answers []ClarifyAnswer) string {
	open := make(map[string]bool, len(state.Questions))
	for _, question := range state.Questions {
		open[question.ID] = true
	}
	for _, answer := range answers {
		if !open[answer.QuestionID] {
			return clarifyReasonUnknownQuestion
		}
	}
	if !openRound(state) {
		return clarifyReasonStaleRound
	}
	seen := make(map[string]bool, len(answers))
	for _, answer := range answers {
		if seen[answer.QuestionID] || !validAnswerText(answer.Text) {
			return clarifyReasonAnswerInvalid
		}
		seen[answer.QuestionID] = true
	}
	return ""
}

func validAnswerText(text string) bool {
	return utf8.ValidString(text) && len(text) <= MaxClarificationAnswerBytes &&
		strings.IndexFunc(text, unicode.IsControl) < 0
}

// appendAnswers appends one clarification section after the request body, so the frontmatter stays unchanged.
func appendAnswers(raw []byte, round int, answers []ClarifyAnswer) []byte {
	var out bytes.Buffer
	out.Write(raw)
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		out.WriteByte('\n')
	}
	out.WriteString("\n" + clarificationHeading + strconv.Itoa(round) + "\n\n")
	for _, answer := range answers {
		out.WriteString("- " + answer.QuestionID + ": " + answer.Text + "\n")
	}
	return out.Bytes()
}

// refuseClarify journals the refusal of an answer submission and logs every refusal. A listing writes no row.
func (c *RunController) refuseClarify(
	ctx context.Context, listing bool, traceID string, refusal clarifyRefusalRecord,
) ControlResponse {
	if !listing {
		_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
			return c.appendClarifyRefusal(tx, traceID, refusal)
		})
		if err != nil {
			return ControlResponse{Version: ControlProtocolVersion, Reason: clarifyReasonJournalUnavailable}
		}
	}
	c.logClarifyRefused(refusal)
	return ControlResponse{Version: ControlProtocolVersion, Reason: refusal.Reason}
}

func (c *RunController) appendClarifyRefusal(tx l1.JournalTx, traceID string, refusal clarifyRefusalRecord) error {
	target := ControlOpRequestClarify
	if refusal.RequestID != "" {
		target = string(refusal.RequestID) + requestFileSuffix
	}
	row, err := c.row(traceID, EventRequestClarificationRefused, target, refusal)
	if err != nil {
		return err
	}
	return tx.AppendInputs([]l1.JournalInput{row})
}

func (c *RunController) logClarifyRefused(refusal clarifyRefusalRecord) {
	attrs := []any{fieldReasonCode, refusal.Reason}
	if refusal.RequestID != "" {
		attrs = append(attrs, fieldRequestID, string(refusal.RequestID))
	}
	if refusal.FileSHA256 != "" {
		attrs = append(attrs, fieldFileSHA256, string(refusal.FileSHA256), fieldRound, refusal.Round)
	}
	c.cfg.Logger.Info(recordClarifyRefused, attrs...)
}
