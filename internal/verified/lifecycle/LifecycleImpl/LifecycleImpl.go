// Package LifecycleImpl
// Dafny module LifecycleImpl compiled into Go

package LifecycleImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_LifecycleModel "github.com/dostark/exaix-go/internal/verified/lifecycle/LifecycleModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_LifecycleModel.Dummy__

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
	return "LifecycleImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) FoldRun(targetRunId _dafny.Sequence, events _dafny.Sequence) m_LifecycleModel.FoldResult {
	var r m_LifecycleModel.FoldResult = m_LifecycleModel.Companion_FoldResult_.Default()
	_ = r
	var _0_current m_LifecycleModel.RunState
	_ = _0_current
	_0_current = m_LifecycleModel.Companion_RunState_.Create_Queued_()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((events).Cardinality())) < 0 {
		var _2_ev m_LifecycleModel.Event
		_ = _2_ev
		_2_ev = (events).Select((_1_i).Uint32()).(m_LifecycleModel.Event)
		if ((_2_ev).Is_StateChanged()) && (_dafny.Companion_Sequence_.Equal((_2_ev).Dtor_runId(), targetRunId)) {
			var _3_state m_LifecycleModel.OptState
			_ = _3_state
			_3_state = (_2_ev).Dtor_state()
			if (_3_state).Is_Absent() {
				r = m_LifecycleModel.Companion_FoldResult_.Create_FoldInvalidState_((_2_ev).Dtor_runId())
				return r
			} else {
				var _4_next m_LifecycleModel.RunState
				_ = _4_next
				_4_next = (_3_state).Dtor_state()
				var _5_check TransitionResult
				_ = _5_check
				var _out0 TransitionResult
				_ = _out0
				_out0 = Companion_Default___.CheckTransition(_0_current, _4_next)
				_5_check = _out0
				if (_5_check).Is_TransitionIllegal() {
					r = m_LifecycleModel.Companion_FoldResult_.Create_FoldIllegalMove_(_0_current, _4_next)
					return r
				}
				_0_current = _4_next
			}
		}
		_1_i = (_1_i).Plus(_dafny.One)
	}
	r = m_LifecycleModel.Companion_FoldResult_.Create_FoldOk_(_0_current)
	return r
}
func (_static *CompanionStruct_Default___) CheckTransition(from m_LifecycleModel.RunState, to m_LifecycleModel.RunState) TransitionResult {
	var r TransitionResult = Companion_TransitionResult_.Default()
	_ = r
	var _0_table _dafny.Map
	_ = _0_table
	_0_table = _dafny.NewMapBuilder().ToMap().UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Queued_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Planning_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Planning_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_AwaitingPlanApproval_(), m_LifecycleModel.Companion_RunState_.Create_Parked_(), m_LifecycleModel.Companion_RunState_.Create_Failed_(), m_LifecycleModel.Companion_RunState_.Create_Completed_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_AwaitingPlanApproval_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Executing_(), m_LifecycleModel.Companion_RunState_.Create_Cancelled_(), m_LifecycleModel.Companion_RunState_.Create_Planning_(), m_LifecycleModel.Companion_RunState_.Create_Completed_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Executing_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Verifying_(), m_LifecycleModel.Companion_RunState_.Create_Parked_(), m_LifecycleModel.Companion_RunState_.Create_Failed_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Verifying_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Executing_(), m_LifecycleModel.Companion_RunState_.Create_AwaitingIntegrationApproval_(), m_LifecycleModel.Companion_RunState_.Create_Parked_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_AwaitingIntegrationApproval_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Integrating_(), m_LifecycleModel.Companion_RunState_.Create_Executing_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Integrating_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Integrated_(), m_LifecycleModel.Companion_RunState_.Create_Executing_())).UpdateUnsafe(m_LifecycleModel.Companion_RunState_.Create_Parked_(), _dafny.SetOf(m_LifecycleModel.Companion_RunState_.Create_Executing_(), m_LifecycleModel.Companion_RunState_.Create_Cancelled_(), m_LifecycleModel.Companion_RunState_.Create_Planning_(), m_LifecycleModel.Companion_RunState_.Create_Escalated_()))
	var _1_legal bool
	_ = _1_legal
	_1_legal = ((_0_table).Contains(from)) && (((_0_table).Get(from).(_dafny.Set)).Contains(to))
	if _1_legal {
		r = Companion_TransitionResult_.Create_TransitionLegal_()
	} else {
		r = Companion_TransitionResult_.Create_TransitionIllegal_(from, to)
	}
	return r
}
func (_static *CompanionStruct_Default___) FoldRunPre(targetRunId _dafny.Sequence, events _dafny.Sequence) bool {
	return true
}
func (_static *CompanionStruct_Default___) CheckTransitionPre(from m_LifecycleModel.RunState, to m_LifecycleModel.RunState) bool {
	return true
}

// End of class Default__

// Definition of datatype TransitionResult
type TransitionResult struct {
	Data_TransitionResult_
}

func (_this TransitionResult) Get_() Data_TransitionResult_ {
	return _this.Data_TransitionResult_
}

type Data_TransitionResult_ interface {
	isTransitionResult()
}

type CompanionStruct_TransitionResult_ struct {
}

var Companion_TransitionResult_ = CompanionStruct_TransitionResult_{}

type TransitionResult_TransitionLegal struct {
}

func (TransitionResult_TransitionLegal) isTransitionResult() {}

func (CompanionStruct_TransitionResult_) Create_TransitionLegal_() TransitionResult {
	return TransitionResult{TransitionResult_TransitionLegal{}}
}

func (_this TransitionResult) Is_TransitionLegal() bool {
	_, ok := _this.Get_().(TransitionResult_TransitionLegal)
	return ok
}

type TransitionResult_TransitionIllegal struct {
	From m_LifecycleModel.RunState
	To   m_LifecycleModel.RunState
}

func (TransitionResult_TransitionIllegal) isTransitionResult() {}

func (CompanionStruct_TransitionResult_) Create_TransitionIllegal_(From m_LifecycleModel.RunState, To m_LifecycleModel.RunState) TransitionResult {
	return TransitionResult{TransitionResult_TransitionIllegal{From, To}}
}

func (_this TransitionResult) Is_TransitionIllegal() bool {
	_, ok := _this.Get_().(TransitionResult_TransitionIllegal)
	return ok
}

func (CompanionStruct_TransitionResult_) Default() TransitionResult {
	return Companion_TransitionResult_.Create_TransitionLegal_()
}

func (_this TransitionResult) Dtor_from() m_LifecycleModel.RunState {
	return _this.Get_().(TransitionResult_TransitionIllegal).From
}

func (_this TransitionResult) Dtor_to() m_LifecycleModel.RunState {
	return _this.Get_().(TransitionResult_TransitionIllegal).To
}

func (_this TransitionResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case TransitionResult_TransitionLegal:
		{
			return "LifecycleImpl.TransitionResult.TransitionLegal"
		}
	case TransitionResult_TransitionIllegal:
		{
			return "LifecycleImpl.TransitionResult.TransitionIllegal" + "(" + _dafny.String(data.From) + ", " + _dafny.String(data.To) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this TransitionResult) Equals(other TransitionResult) bool {
	switch data1 := _this.Get_().(type) {
	case TransitionResult_TransitionLegal:
		{
			_, ok := other.Get_().(TransitionResult_TransitionLegal)
			return ok
		}
	case TransitionResult_TransitionIllegal:
		{
			data2, ok := other.Get_().(TransitionResult_TransitionIllegal)
			return ok && data1.From.Equals(data2.From) && data1.To.Equals(data2.To)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this TransitionResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(TransitionResult)
	return ok && _this.Equals(typed)
}

func Type_TransitionResult_() _dafny.TypeDescriptor {
	return type_TransitionResult_{}
}

type type_TransitionResult_ struct {
}

func (_this type_TransitionResult_) Default() interface{} {
	return Companion_TransitionResult_.Default()
}

func (_this type_TransitionResult_) String() string {
	return "LifecycleImpl.TransitionResult"
}
func (_this TransitionResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = TransitionResult{}

// End of datatype TransitionResult
