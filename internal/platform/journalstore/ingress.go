package journalstore

import "context"

const ingressAdmittedQuery = "SELECT count(*) FROM activity WHERE action_type = 'factory.ingress.admitted' " +
	"AND CASE WHEN json_valid(payload) THEN json_extract(payload, '$.ingress_key') = ? END"

// IngressAdmitted reports whether one ingress key already committed in this transaction scope.
func (v *writeTx) IngressAdmitted(ingressKey string) (bool, error) {
	if ingressKey == "" {
		return false, failure(v.ctx, context.Canceled, StoreWriteFailed)
	}
	var count int
	if err := v.tx.QueryRowContext(v.ctx, ingressAdmittedQuery, ingressKey).Scan(&count); err != nil {
		return false, failure(v.ctx, err, StoreWriteFailed)
	}
	return count > 0, nil
}
