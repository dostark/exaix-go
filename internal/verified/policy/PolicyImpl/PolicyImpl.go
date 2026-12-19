// Package PolicyImpl
// Dafny module PolicyImpl compiled into Go

package PolicyImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_PolicyModel "github.com/dostark/exaix-go/internal/verified/policy/PolicyModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_PolicyModel.Dummy__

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
	return "PolicyImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) Decide(inp m_PolicyModel.Input) m_PolicyModel.EvalOutcome {
	var r m_PolicyModel.EvalOutcome = m_PolicyModel.Companion_EvalOutcome_.Default()
	_ = r
	if !((((((((inp).Dtor_authority()).Dtor_bindingMatches()) && (((inp).Dtor_authority()).Dtor_complete())) && (((inp).Dtor_authority()).Dtor_sameTenant())) && (((inp).Dtor_authority()).Dtor_freshGeneration())) && (((inp).Dtor_authority()).Dtor_policyRevisionMatches())) && (((inp).Dtor_authority()).Dtor_delegationSatisfied())) {
		r = m_PolicyModel.Companion_EvalOutcome_.Create_Denied_()
		return r
	}
	var _0_summary m_PolicyModel.Summary
	_ = _0_summary
	_0_summary = m_PolicyModel.Companion_Summary_.Create_NoRule_()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((((inp).Dtor_policy()).Dtor_rules()).Cardinality())) < 0 {
		var _2_rule m_PolicyModel.Rule
		_ = _2_rule
		_2_rule = (((inp).Dtor_policy()).Dtor_rules()).Select((_1_i).Uint32()).(m_PolicyModel.Rule)
		if (_2_rule).Dtor_actionMatches() {
			if (_2_rule).Dtor_patternInvalid() {
				_0_summary = m_PolicyModel.Companion_Summary_.Create_DenyFound_()
			} else if (_2_rule).Dtor_patternMatches() {
				if ((_2_rule).Dtor_outcome()).Equals(m_PolicyModel.Companion_Outcome_.Create_DenyRule_()) {
					_0_summary = m_PolicyModel.Companion_Summary_.Create_DenyFound_()
				} else if ((_2_rule).Dtor_outcome()).Equals(m_PolicyModel.Companion_Outcome_.Create_AskRule_()) {
					if !(_0_summary).Equals(m_PolicyModel.Companion_Summary_.Create_DenyFound_()) {
						_0_summary = m_PolicyModel.Companion_Summary_.Create_AskFound_()
					}
				} else {
					if (_0_summary).Equals(m_PolicyModel.Companion_Summary_.Create_NoRule_()) {
						_0_summary = m_PolicyModel.Companion_Summary_.Create_AllowFound_()
					}
				}
			}
		}
		_1_i = (_1_i).Plus(_dafny.One)
	}
	var _3_base m_PolicyModel.BaseOutcome
	_ = _3_base
	_3_base = m_PolicyModel.Companion_BaseOutcome_.Create_BaseDeny_()
	if (_0_summary).Equals(m_PolicyModel.Companion_Summary_.Create_AskFound_()) {
		_3_base = m_PolicyModel.Companion_BaseOutcome_.Create_BaseAsk_()
	} else if (_0_summary).Equals(m_PolicyModel.Companion_Summary_.Create_AllowFound_()) {
		_3_base = m_PolicyModel.Companion_BaseOutcome_.Create_BaseAllow_()
	} else if (_0_summary).Equals(m_PolicyModel.Companion_Summary_.Create_NoRule_()) {
		if (((inp).Dtor_policy()).Dtor_defaultOutcome()).Equals(m_PolicyModel.Companion_Outcome_.Create_AskRule_()) {
			_3_base = m_PolicyModel.Companion_BaseOutcome_.Create_BaseAsk_()
		}
	}
	if (_3_base).Equals(m_PolicyModel.Companion_BaseOutcome_.Create_BaseDeny_()) {
		r = m_PolicyModel.Companion_EvalOutcome_.Create_Denied_()
		return r
	}
	if ((inp).Dtor_gate()).Equals(m_PolicyModel.Companion_Gate_.Create_UnknownGate_()) {
		r = m_PolicyModel.Companion_EvalOutcome_.Create_Denied_()
	} else if ((inp).Dtor_profile()).Equals(m_PolicyModel.Companion_Profile_.Create_UnknownProfile_()) {
		r = m_PolicyModel.Companion_EvalOutcome_.Create_Denied_()
	} else if ((inp).Dtor_gate()).Equals(m_PolicyModel.Companion_Gate_.Create_IntegrationGate_()) {
		if ((((((inp).Dtor_approver()).Dtor_kind()).Equals(m_PolicyModel.Companion_ApproverKind_.Create_Person_())) && (!_dafny.Companion_Sequence_.Equal(((inp).Dtor_approver()).Dtor_subject(), _dafny.UnicodeSeqOfUtf8Bytes("")))) && (!_dafny.Companion_Sequence_.Equal((inp).Dtor_requester(), _dafny.UnicodeSeqOfUtf8Bytes("")))) && (!_dafny.Companion_Sequence_.Equal(((inp).Dtor_approver()).Dtor_subject(), (inp).Dtor_requester())) {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_Approved_()
		} else {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_ApprovalRequired_()
		}
	} else if (((inp).Dtor_gate()).Equals(m_PolicyModel.Companion_Gate_.Create_PlanGate_())) && ((((inp).Dtor_privileged()) || (!((inp).Dtor_planAutoApproveOptIn()))) || (!((inp).Dtor_criticReviewPassed()))) {
		if ((((inp).Dtor_approver()).Dtor_kind()).Equals(m_PolicyModel.Companion_ApproverKind_.Create_Person_())) && (!_dafny.Companion_Sequence_.Equal(((inp).Dtor_approver()).Dtor_subject(), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_Approved_()
		} else {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_ApprovalRequired_()
		}
	} else if (_3_base).Equals(m_PolicyModel.Companion_BaseOutcome_.Create_BaseAsk_()) {
		if ((((inp).Dtor_approver()).Dtor_kind()).Equals(m_PolicyModel.Companion_ApproverKind_.Create_Person_())) && (!_dafny.Companion_Sequence_.Equal(((inp).Dtor_approver()).Dtor_subject(), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_Approved_()
		} else {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_ApprovalRequired_()
		}
	} else if ((inp).Dtor_privileged()) && (!((inp).Dtor_profile()).Equals(m_PolicyModel.Companion_Profile_.Create_Solo_())) {
		if ((((inp).Dtor_approver()).Dtor_kind()).Equals(m_PolicyModel.Companion_ApproverKind_.Create_Person_())) && (!_dafny.Companion_Sequence_.Equal(((inp).Dtor_approver()).Dtor_subject(), _dafny.UnicodeSeqOfUtf8Bytes(""))) {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_Approved_()
		} else {
			r = m_PolicyModel.Companion_EvalOutcome_.Create_ApprovalRequired_()
		}
	} else {
		r = m_PolicyModel.Companion_EvalOutcome_.Create_Approved_()
	}
	return r
}
func (_static *CompanionStruct_Default___) DecidePre(inp m_PolicyModel.Input) bool {
	return true
}

// End of class Default__
