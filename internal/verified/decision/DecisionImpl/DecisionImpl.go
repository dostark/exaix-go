// Package DecisionImpl
// Dafny module DecisionImpl compiled into Go

package DecisionImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_DecisionModel "github.com/dostark/exaix-go/internal/verified/decision/DecisionModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_DecisionModel.Dummy__

type Dummy__ struct{}

// Definition of class Default__
type Default__ struct {
	dummy byte
}

func New_Default___() *Default__ {
	_this := Default__{}

	return &_this
}

type CompanionStruct_Default___ struct {
}

var Companion_Default___ = CompanionStruct_Default___{}

func (_this *Default__) Equals(other *Default__) bool {
	return _this == other
}

func (_this *Default__) EqualsGeneric(x interface{}) bool {
	other, ok := x.(*Default__)
	return ok && _this.Equals(other)
}

func (*Default__) String() string {
	return "DecisionImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) Consume(alreadyConsumed bool, decisionId _dafny.Sequence, decisionRun _dafny.Sequence, expectedRun _dafny.Sequence, decisionGate m_DecisionModel.Gate, expectedGate m_DecisionModel.Gate, decisionScope m_DecisionModel.DecisionScope, expectedScope m_DecisionModel.DecisionScope) m_DecisionModel.ConsumeResult {
	var r m_DecisionModel.ConsumeResult = m_DecisionModel.Companion_ConsumeResult_.Default()
	_ = r
	if ((((_dafny.Companion_Sequence_.Equal(decisionId, _dafny.UnicodeSeqOfUtf8Bytes(""))) || (_dafny.Companion_Sequence_.Equal(expectedRun, _dafny.UnicodeSeqOfUtf8Bytes("")))) || (!_dafny.Companion_Sequence_.Equal(decisionRun, expectedRun))) || (!(decisionGate).Equals(expectedGate))) || (!(m_DecisionModel.Companion_Default___.ScopeMatches(expectedGate, decisionScope, expectedScope))) {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_ScopeMismatch_()
	} else if alreadyConsumed {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_AlreadyConsumed_()
	} else {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_ConsumeAllowed_()
	}
	return r
}
func (_static *CompanionStruct_Default___) FoldGrant(events _dafny.Sequence, expired bool) m_DecisionModel.GrantFoldResult {
	var r m_DecisionModel.GrantFoldResult = m_DecisionModel.Companion_GrantFoldResult_.Default()
	_ = r
	var _0_state m_DecisionModel.GrantState
	_ = _0_state
	_0_state = m_DecisionModel.Companion_GrantState_.Create_GrantPending_()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((events).Cardinality())) < 0 {
		if ((events).Select((_1_i).Uint32()).(m_DecisionModel.GrantEvent)).Is_GrantUnset() {
			r = m_DecisionModel.Companion_GrantFoldResult_.Create_GrantMissingState_(_1_i)
			return r
		} else if ((events).Select((_1_i).Uint32()).(m_DecisionModel.GrantEvent)).Is_GrantUnknown() {
			r = m_DecisionModel.Companion_GrantFoldResult_.Create_GrantIllegalMove_(_1_i, _0_state)
			return r
		} else {
			var _2_next m_DecisionModel.GrantState
			_ = _2_next
			_2_next = ((events).Select((_1_i).Uint32()).(m_DecisionModel.GrantEvent)).Dtor_state()
			if !(m_DecisionModel.Companion_Default___.IsLegalGrantMove(_0_state, _2_next)) {
				r = m_DecisionModel.Companion_GrantFoldResult_.Create_GrantIllegalMove_(_1_i, _0_state)
				return r
			}
			_0_state = _2_next
		}
		_1_i = (_1_i).Plus(_dafny.One)
	}
	r = m_DecisionModel.Companion_Default___.ApplyGrantExpiry(m_DecisionModel.Companion_GrantFoldResult_.Create_GrantFoldOk_(_0_state), expired)
	return r
}
func (_static *CompanionStruct_Default___) CheckGrant(state m_DecisionModel.GrantState, grantScope m_DecisionModel.GrantScope, expectedScope m_DecisionModel.GrantScope) m_DecisionModel.GrantCheckResult {
	var r m_DecisionModel.GrantCheckResult = m_DecisionModel.Companion_GrantCheckResult_.Default()
	_ = r
	var _source0 m_DecisionModel.GrantState = state
	_ = _source0
	{
		{
			if _source0.Is_GrantPending() {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckNotApproved_()
				goto Lmatch0
			}
		}
		{
			if _source0.Is_GrantConsumed() {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckConsumed_()
				goto Lmatch0
			}
		}
		{
			if _source0.Is_GrantRevoked() {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckRevoked_()
				goto Lmatch0
			}
		}
		{
			if _source0.Is_GrantExpired() {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckExpired_()
				goto Lmatch0
			}
		}
		{
			if m_DecisionModel.Companion_Default___.ScopeEquals(grantScope, expectedScope) {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckUsable_()
			} else {
				r = m_DecisionModel.Companion_GrantCheckResult_.Create_CheckScopeMismatch_()
			}
		}
		goto Lmatch0
	}
Lmatch0:
	return r
}
func (_static *CompanionStruct_Default___) ConsumePre(alreadyConsumed bool, decisionId _dafny.Sequence, decisionRun _dafny.Sequence, expectedRun _dafny.Sequence, decisionGate m_DecisionModel.Gate, expectedGate m_DecisionModel.Gate, decisionScope m_DecisionModel.DecisionScope, expectedScope m_DecisionModel.DecisionScope) bool {
	return true
}
func (_static *CompanionStruct_Default___) FoldGrantPre(events _dafny.Sequence, expired bool) bool {
	return true
}
func (_static *CompanionStruct_Default___) CheckGrantPre(state m_DecisionModel.GrantState, grantScope m_DecisionModel.GrantScope, expectedScope m_DecisionModel.GrantScope) bool {
	return true
}

// End of class Default__
