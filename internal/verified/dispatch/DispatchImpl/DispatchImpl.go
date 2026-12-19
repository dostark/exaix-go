// Package DispatchImpl
// Dafny module DispatchImpl compiled into Go

package DispatchImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_DispatchModel "github.com/dostark/exaix-go/internal/verified/dispatch/DispatchModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_DispatchModel.Dummy__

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
	return "DispatchImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) Evaluate(req m_DispatchModel.Request) m_DispatchModel.DispatchStatus {
	var r m_DispatchModel.DispatchStatus = m_DispatchModel.Companion_DispatchStatus_.Default()
	_ = r
	if !((req).Dtor_policy()).Equals(m_DispatchModel.Companion_PolicyEval_.Create_PApproved_()) {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedPolicy_()
		return r
	}
	var _0_workAllowed bool
	_ = _0_workAllowed
	var _source0 m_DispatchModel.Deliverable = ((req).Dtor_run()).Dtor_deliverable()
	_ = _source0
	{
		{
			if _source0.Is_InvalidDeliverable() {
				_0_workAllowed = false
				goto Lmatch0
			}
		}
		{
			if _source0.Is_OtherDeliverable() {
				_0_workAllowed = ((req).Dtor_purpose()).Equals(m_DispatchModel.Companion_Purpose_.Create_OtherWork_())
				goto Lmatch0
			}
		}
		{
			_0_workAllowed = true
		}
		goto Lmatch0
	}
Lmatch0:
	if !(_0_workAllowed) {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedPolicy_()
		return r
	}
	if (!(((req).Dtor_run()).Dtor_parentSet())) && (((req).Dtor_run()).Dtor_hasChildClass()) {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedGrant_()
		return r
	}
	if ((req).Dtor_run()).Dtor_parentSet() {
		var _1_decisionAllowed bool
		_ = _1_decisionAllowed
		var _source1 m_DispatchModel.DecisionRef = (req).Dtor_decision()
		_ = _source1
		{
			{
				if _source1.Is_NoDecision() {
					_1_decisionAllowed = true
					goto Lmatch1
				}
			}
			{
				var _2_runId _dafny.Sequence = _source1.Get_().(m_DispatchModel.DecisionRef_Decision).RunId
				_ = _2_runId
				var _3_repoId _dafny.Sequence = _source1.Get_().(m_DispatchModel.DecisionRef_Decision).RepoId
				_ = _3_repoId
				var _4_integrationSet bool = _source1.Get_().(m_DispatchModel.DecisionRef_Decision).IntegrationSet
				_ = _4_integrationSet
				_1_decisionAllowed = (_dafny.Companion_Sequence_.Equal(_2_runId, ((req).Dtor_run()).Dtor_runId())) && ((!(_4_integrationSet)) || (_dafny.Companion_Sequence_.Equal(_3_repoId, ((req).Dtor_run()).Dtor_repoId())))
			}
			goto Lmatch1
		}
	Lmatch1:
		var _5_grantAllowed bool
		_ = _5_grantAllowed
		var _source2 m_DispatchModel.GrantRef = (req).Dtor_grant()
		_ = _source2
		{
			{
				if _source2.Is_NoGrant() {
					_5_grantAllowed = true
					goto Lmatch2
				}
			}
			{
				var _6_runId _dafny.Sequence = _source2.Get_().(m_DispatchModel.GrantRef_Grant).RunId
				_ = _6_runId
				var _7_resourceId _dafny.Sequence = _source2.Get_().(m_DispatchModel.GrantRef_Grant).ResourceId
				_ = _7_resourceId
				_5_grantAllowed = (_dafny.Companion_Sequence_.Equal(_6_runId, ((req).Dtor_run()).Dtor_runId())) && (_dafny.Companion_Sequence_.Equal(_7_resourceId, ((req).Dtor_run()).Dtor_repoId()))
			}
			goto Lmatch2
		}
	Lmatch2:
		var _8_childAllowed bool
		_ = _8_childAllowed
		_8_childAllowed = (((!_dafny.Companion_Sequence_.Equal(((req).Dtor_run()).Dtor_runId(), _dafny.UnicodeSeqOfUtf8Bytes(""))) && (!_dafny.Companion_Sequence_.Equal(((req).Dtor_run()).Dtor_repoId(), _dafny.UnicodeSeqOfUtf8Bytes("")))) && (_1_decisionAllowed)) && (_5_grantAllowed)
		if !(_8_childAllowed) {
			r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedGrant_()
			return r
		}
	}
	var _9_runOver bool
	_ = _9_runOver
	var _source3 m_DispatchModel.OptionalCap = ((req).Dtor_budget()).Dtor_runCap()
	_ = _source3
	{
		{
			if _source3.Is_NoCap() {
				_9_runOver = false
				goto Lmatch3
			}
		}
		{
			var _10_limit _dafny.Int = _source3.Get_().(m_DispatchModel.OptionalCap_Cap).Value
			_ = _10_limit
			var _source4 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_runSpend()
			_ = _source4
			{
				{
					if _source4.Is_Invalid() {
						_9_runOver = true
						goto Lmatch4
					}
				}
				{
					var _11_s _dafny.Int = _source4.Get_().(m_DispatchModel.Amount_Valid).Value
					_ = _11_s
					var _source5 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_estimate()
					_ = _source5
					{
						{
							if _source5.Is_Invalid() {
								_9_runOver = true
								goto Lmatch5
							}
						}
						{
							var _12_e _dafny.Int = _source5.Get_().(m_DispatchModel.Amount_Valid).Value
							_ = _12_e
							_9_runOver = ((((_10_limit).Sign() == -1) || ((_11_s).Sign() == -1)) || ((_12_e).Sign() == -1)) || (((_11_s).Plus(_12_e)).Cmp(_10_limit) > 0)
						}
						goto Lmatch5
					}
				Lmatch5:
				}
				goto Lmatch4
			}
		Lmatch4:
		}
		goto Lmatch3
	}
Lmatch3:
	if _9_runOver {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedBudget_(m_DispatchModel.Companion_BudgetScope_.Create_RunScope_())
		return r
	}
	var _13_repoOver bool
	_ = _13_repoOver
	var _source6 m_DispatchModel.OptionalCap = ((req).Dtor_budget()).Dtor_repoCap()
	_ = _source6
	{
		{
			if _source6.Is_NoCap() {
				_13_repoOver = false
				goto Lmatch6
			}
		}
		{
			var _14_limit _dafny.Int = _source6.Get_().(m_DispatchModel.OptionalCap_Cap).Value
			_ = _14_limit
			var _source7 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_repoSpend()
			_ = _source7
			{
				{
					if _source7.Is_Invalid() {
						_13_repoOver = true
						goto Lmatch7
					}
				}
				{
					var _15_s _dafny.Int = _source7.Get_().(m_DispatchModel.Amount_Valid).Value
					_ = _15_s
					var _source8 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_estimate()
					_ = _source8
					{
						{
							if _source8.Is_Invalid() {
								_13_repoOver = true
								goto Lmatch8
							}
						}
						{
							var _16_e _dafny.Int = _source8.Get_().(m_DispatchModel.Amount_Valid).Value
							_ = _16_e
							_13_repoOver = ((((_14_limit).Sign() == -1) || ((_15_s).Sign() == -1)) || ((_16_e).Sign() == -1)) || (((_15_s).Plus(_16_e)).Cmp(_14_limit) > 0)
						}
						goto Lmatch8
					}
				Lmatch8:
				}
				goto Lmatch7
			}
		Lmatch7:
		}
		goto Lmatch6
	}
Lmatch6:
	if _13_repoOver {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedBudget_(m_DispatchModel.Companion_BudgetScope_.Create_RepoScope_())
		return r
	}
	var _17_dailyOver bool
	_ = _17_dailyOver
	var _source9 m_DispatchModel.OptionalCap = ((req).Dtor_budget()).Dtor_dailyCap()
	_ = _source9
	{
		{
			if _source9.Is_NoCap() {
				_17_dailyOver = false
				goto Lmatch9
			}
		}
		{
			var _18_limit _dafny.Int = _source9.Get_().(m_DispatchModel.OptionalCap_Cap).Value
			_ = _18_limit
			var _source10 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_dailySpend()
			_ = _source10
			{
				{
					if _source10.Is_Invalid() {
						_17_dailyOver = true
						goto Lmatch10
					}
				}
				{
					var _19_s _dafny.Int = _source10.Get_().(m_DispatchModel.Amount_Valid).Value
					_ = _19_s
					var _source11 m_DispatchModel.Amount = ((req).Dtor_budget()).Dtor_estimate()
					_ = _source11
					{
						{
							if _source11.Is_Invalid() {
								_17_dailyOver = true
								goto Lmatch11
							}
						}
						{
							var _20_e _dafny.Int = _source11.Get_().(m_DispatchModel.Amount_Valid).Value
							_ = _20_e
							_17_dailyOver = ((((_18_limit).Sign() == -1) || ((_19_s).Sign() == -1)) || ((_20_e).Sign() == -1)) || (((_19_s).Plus(_20_e)).Cmp(_18_limit) > 0)
						}
						goto Lmatch11
					}
				Lmatch11:
				}
				goto Lmatch10
			}
		Lmatch10:
		}
		goto Lmatch9
	}
Lmatch9:
	if _17_dailyOver {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_BlockedBudget_(m_DispatchModel.Companion_BudgetScope_.Create_DailyScope_())
		return r
	}
	if (((req).Dtor_budget()).Dtor_runningSlots()).Cmp(((req).Dtor_budget()).Dtor_maxSlots()) >= 0 {
		r = m_DispatchModel.Companion_DispatchStatus_.Create_Queued_()
		return r
	}
	r = m_DispatchModel.Companion_DispatchStatus_.Create_Allowed_()
	return r
}
func (_static *CompanionStruct_Default___) EvaluatePre(req m_DispatchModel.Request) bool {
	return true
}

// End of class Default__
