// Package LifecycleModel
// Dafny module LifecycleModel compiled into Go

package LifecycleModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype RunState
type RunState struct {
	Data_RunState_
}

func (_this RunState) Get_() Data_RunState_ {
	return _this.Data_RunState_
}

type Data_RunState_ interface {
	isRunState()
}

type CompanionStruct_RunState_ struct {
}

var Companion_RunState_ = CompanionStruct_RunState_{}

type RunState_Queued struct {
}

func (RunState_Queued) isRunState() {}

func (CompanionStruct_RunState_) Create_Queued_() RunState {
	return RunState{RunState_Queued{}}
}

func (_this RunState) Is_Queued() bool {
	_, ok := _this.Get_().(RunState_Queued)
	return ok
}

type RunState_Planning struct {
}

func (RunState_Planning) isRunState() {}

func (CompanionStruct_RunState_) Create_Planning_() RunState {
	return RunState{RunState_Planning{}}
}

func (_this RunState) Is_Planning() bool {
	_, ok := _this.Get_().(RunState_Planning)
	return ok
}

type RunState_AwaitingPlanApproval struct {
}

func (RunState_AwaitingPlanApproval) isRunState() {}

func (CompanionStruct_RunState_) Create_AwaitingPlanApproval_() RunState {
	return RunState{RunState_AwaitingPlanApproval{}}
}

func (_this RunState) Is_AwaitingPlanApproval() bool {
	_, ok := _this.Get_().(RunState_AwaitingPlanApproval)
	return ok
}

type RunState_Executing struct {
}

func (RunState_Executing) isRunState() {}

func (CompanionStruct_RunState_) Create_Executing_() RunState {
	return RunState{RunState_Executing{}}
}

func (_this RunState) Is_Executing() bool {
	_, ok := _this.Get_().(RunState_Executing)
	return ok
}

type RunState_Verifying struct {
}

func (RunState_Verifying) isRunState() {}

func (CompanionStruct_RunState_) Create_Verifying_() RunState {
	return RunState{RunState_Verifying{}}
}

func (_this RunState) Is_Verifying() bool {
	_, ok := _this.Get_().(RunState_Verifying)
	return ok
}

type RunState_AwaitingIntegrationApproval struct {
}

func (RunState_AwaitingIntegrationApproval) isRunState() {}

func (CompanionStruct_RunState_) Create_AwaitingIntegrationApproval_() RunState {
	return RunState{RunState_AwaitingIntegrationApproval{}}
}

func (_this RunState) Is_AwaitingIntegrationApproval() bool {
	_, ok := _this.Get_().(RunState_AwaitingIntegrationApproval)
	return ok
}

type RunState_Integrating struct {
}

func (RunState_Integrating) isRunState() {}

func (CompanionStruct_RunState_) Create_Integrating_() RunState {
	return RunState{RunState_Integrating{}}
}

func (_this RunState) Is_Integrating() bool {
	_, ok := _this.Get_().(RunState_Integrating)
	return ok
}

type RunState_Integrated struct {
}

func (RunState_Integrated) isRunState() {}

func (CompanionStruct_RunState_) Create_Integrated_() RunState {
	return RunState{RunState_Integrated{}}
}

func (_this RunState) Is_Integrated() bool {
	_, ok := _this.Get_().(RunState_Integrated)
	return ok
}

type RunState_Parked struct {
}

func (RunState_Parked) isRunState() {}

func (CompanionStruct_RunState_) Create_Parked_() RunState {
	return RunState{RunState_Parked{}}
}

func (_this RunState) Is_Parked() bool {
	_, ok := _this.Get_().(RunState_Parked)
	return ok
}

type RunState_Escalated struct {
}

func (RunState_Escalated) isRunState() {}

func (CompanionStruct_RunState_) Create_Escalated_() RunState {
	return RunState{RunState_Escalated{}}
}

func (_this RunState) Is_Escalated() bool {
	_, ok := _this.Get_().(RunState_Escalated)
	return ok
}

type RunState_Failed struct {
}

func (RunState_Failed) isRunState() {}

func (CompanionStruct_RunState_) Create_Failed_() RunState {
	return RunState{RunState_Failed{}}
}

func (_this RunState) Is_Failed() bool {
	_, ok := _this.Get_().(RunState_Failed)
	return ok
}

type RunState_Cancelled struct {
}

func (RunState_Cancelled) isRunState() {}

func (CompanionStruct_RunState_) Create_Cancelled_() RunState {
	return RunState{RunState_Cancelled{}}
}

func (_this RunState) Is_Cancelled() bool {
	_, ok := _this.Get_().(RunState_Cancelled)
	return ok
}

type RunState_Completed struct {
}

func (RunState_Completed) isRunState() {}

func (CompanionStruct_RunState_) Create_Completed_() RunState {
	return RunState{RunState_Completed{}}
}

func (_this RunState) Is_Completed() bool {
	_, ok := _this.Get_().(RunState_Completed)
	return ok
}

func (CompanionStruct_RunState_) Default() RunState {
	return Companion_RunState_.Create_Queued_()
}

func (_ CompanionStruct_RunState_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_RunState_.Create_Queued_(), true
		case 1:
			return Companion_RunState_.Create_Planning_(), true
		case 2:
			return Companion_RunState_.Create_AwaitingPlanApproval_(), true
		case 3:
			return Companion_RunState_.Create_Executing_(), true
		case 4:
			return Companion_RunState_.Create_Verifying_(), true
		case 5:
			return Companion_RunState_.Create_AwaitingIntegrationApproval_(), true
		case 6:
			return Companion_RunState_.Create_Integrating_(), true
		case 7:
			return Companion_RunState_.Create_Integrated_(), true
		case 8:
			return Companion_RunState_.Create_Parked_(), true
		case 9:
			return Companion_RunState_.Create_Escalated_(), true
		case 10:
			return Companion_RunState_.Create_Failed_(), true
		case 11:
			return Companion_RunState_.Create_Cancelled_(), true
		case 12:
			return Companion_RunState_.Create_Completed_(), true
		default:
			return RunState{}, false
		}
	}
}

func (_this RunState) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case RunState_Queued:
		{
			return "LifecycleModel.RunState.Queued"
		}
	case RunState_Planning:
		{
			return "LifecycleModel.RunState.Planning"
		}
	case RunState_AwaitingPlanApproval:
		{
			return "LifecycleModel.RunState.AwaitingPlanApproval"
		}
	case RunState_Executing:
		{
			return "LifecycleModel.RunState.Executing"
		}
	case RunState_Verifying:
		{
			return "LifecycleModel.RunState.Verifying"
		}
	case RunState_AwaitingIntegrationApproval:
		{
			return "LifecycleModel.RunState.AwaitingIntegrationApproval"
		}
	case RunState_Integrating:
		{
			return "LifecycleModel.RunState.Integrating"
		}
	case RunState_Integrated:
		{
			return "LifecycleModel.RunState.Integrated"
		}
	case RunState_Parked:
		{
			return "LifecycleModel.RunState.Parked"
		}
	case RunState_Escalated:
		{
			return "LifecycleModel.RunState.Escalated"
		}
	case RunState_Failed:
		{
			return "LifecycleModel.RunState.Failed"
		}
	case RunState_Cancelled:
		{
			return "LifecycleModel.RunState.Cancelled"
		}
	case RunState_Completed:
		{
			return "LifecycleModel.RunState.Completed"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this RunState) Equals(other RunState) bool {
	switch _this.Get_().(type) {
	case RunState_Queued:
		{
			_, ok := other.Get_().(RunState_Queued)
			return ok
		}
	case RunState_Planning:
		{
			_, ok := other.Get_().(RunState_Planning)
			return ok
		}
	case RunState_AwaitingPlanApproval:
		{
			_, ok := other.Get_().(RunState_AwaitingPlanApproval)
			return ok
		}
	case RunState_Executing:
		{
			_, ok := other.Get_().(RunState_Executing)
			return ok
		}
	case RunState_Verifying:
		{
			_, ok := other.Get_().(RunState_Verifying)
			return ok
		}
	case RunState_AwaitingIntegrationApproval:
		{
			_, ok := other.Get_().(RunState_AwaitingIntegrationApproval)
			return ok
		}
	case RunState_Integrating:
		{
			_, ok := other.Get_().(RunState_Integrating)
			return ok
		}
	case RunState_Integrated:
		{
			_, ok := other.Get_().(RunState_Integrated)
			return ok
		}
	case RunState_Parked:
		{
			_, ok := other.Get_().(RunState_Parked)
			return ok
		}
	case RunState_Escalated:
		{
			_, ok := other.Get_().(RunState_Escalated)
			return ok
		}
	case RunState_Failed:
		{
			_, ok := other.Get_().(RunState_Failed)
			return ok
		}
	case RunState_Cancelled:
		{
			_, ok := other.Get_().(RunState_Cancelled)
			return ok
		}
	case RunState_Completed:
		{
			_, ok := other.Get_().(RunState_Completed)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this RunState) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(RunState)
	return ok && _this.Equals(typed)
}

func Type_RunState_() _dafny.TypeDescriptor {
	return type_RunState_{}
}

type type_RunState_ struct {
}

func (_this type_RunState_) Default() interface{} {
	return Companion_RunState_.Default()
}

func (_this type_RunState_) String() string {
	return "LifecycleModel.RunState"
}
func (_this RunState) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = RunState{}

// End of datatype RunState

// Definition of datatype OptState
type OptState struct {
	Data_OptState_
}

func (_this OptState) Get_() Data_OptState_ {
	return _this.Data_OptState_
}

type Data_OptState_ interface {
	isOptState()
}

type CompanionStruct_OptState_ struct {
}

var Companion_OptState_ = CompanionStruct_OptState_{}

type OptState_Absent struct {
}

func (OptState_Absent) isOptState() {}

func (CompanionStruct_OptState_) Create_Absent_() OptState {
	return OptState{OptState_Absent{}}
}

func (_this OptState) Is_Absent() bool {
	_, ok := _this.Get_().(OptState_Absent)
	return ok
}

type OptState_Present struct {
	State RunState
}

func (OptState_Present) isOptState() {}

func (CompanionStruct_OptState_) Create_Present_(State RunState) OptState {
	return OptState{OptState_Present{State}}
}

func (_this OptState) Is_Present() bool {
	_, ok := _this.Get_().(OptState_Present)
	return ok
}

func (CompanionStruct_OptState_) Default() OptState {
	return Companion_OptState_.Create_Absent_()
}

func (_this OptState) Dtor_state() RunState {
	return _this.Get_().(OptState_Present).State
}

func (_this OptState) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptState_Absent:
		{
			return "LifecycleModel.OptState.Absent"
		}
	case OptState_Present:
		{
			return "LifecycleModel.OptState.Present" + "(" + _dafny.String(data.State) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptState) Equals(other OptState) bool {
	switch data1 := _this.Get_().(type) {
	case OptState_Absent:
		{
			_, ok := other.Get_().(OptState_Absent)
			return ok
		}
	case OptState_Present:
		{
			data2, ok := other.Get_().(OptState_Present)
			return ok && data1.State.Equals(data2.State)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptState) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptState)
	return ok && _this.Equals(typed)
}

func Type_OptState_() _dafny.TypeDescriptor {
	return type_OptState_{}
}

type type_OptState_ struct {
}

func (_this type_OptState_) Default() interface{} {
	return Companion_OptState_.Default()
}

func (_this type_OptState_) String() string {
	return "LifecycleModel.OptState"
}
func (_this OptState) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptState{}

// End of datatype OptState

// Definition of datatype Event
type Event struct {
	Data_Event_
}

func (_this Event) Get_() Data_Event_ {
	return _this.Data_Event_
}

type Data_Event_ interface {
	isEvent()
}

type CompanionStruct_Event_ struct {
}

var Companion_Event_ = CompanionStruct_Event_{}

type Event_StateChanged struct {
	RunId _dafny.Sequence
	State OptState
}

func (Event_StateChanged) isEvent() {}

func (CompanionStruct_Event_) Create_StateChanged_(RunId _dafny.Sequence, State OptState) Event {
	return Event{Event_StateChanged{RunId, State}}
}

func (_this Event) Is_StateChanged() bool {
	_, ok := _this.Get_().(Event_StateChanged)
	return ok
}

type Event_Unrelated struct {
}

func (Event_Unrelated) isEvent() {}

func (CompanionStruct_Event_) Create_Unrelated_() Event {
	return Event{Event_Unrelated{}}
}

func (_this Event) Is_Unrelated() bool {
	_, ok := _this.Get_().(Event_Unrelated)
	return ok
}

func (CompanionStruct_Event_) Default() Event {
	return Companion_Event_.Create_StateChanged_(_dafny.EmptySeq, Companion_OptState_.Default())
}

func (_this Event) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(Event_StateChanged).RunId
}

func (_this Event) Dtor_state() OptState {
	return _this.Get_().(Event_StateChanged).State
}

func (_this Event) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Event_StateChanged:
		{
			return "LifecycleModel.Event.StateChanged" + "(" + data.RunId.VerbatimString(true) + ", " + _dafny.String(data.State) + ")"
		}
	case Event_Unrelated:
		{
			return "LifecycleModel.Event.Unrelated"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Event) Equals(other Event) bool {
	switch data1 := _this.Get_().(type) {
	case Event_StateChanged:
		{
			data2, ok := other.Get_().(Event_StateChanged)
			return ok && data1.RunId.Equals(data2.RunId) && data1.State.Equals(data2.State)
		}
	case Event_Unrelated:
		{
			_, ok := other.Get_().(Event_Unrelated)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Event) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Event)
	return ok && _this.Equals(typed)
}

func Type_Event_() _dafny.TypeDescriptor {
	return type_Event_{}
}

type type_Event_ struct {
}

func (_this type_Event_) Default() interface{} {
	return Companion_Event_.Default()
}

func (_this type_Event_) String() string {
	return "LifecycleModel.Event"
}
func (_this Event) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Event{}

// End of datatype Event

// Definition of datatype FoldResult
type FoldResult struct {
	Data_FoldResult_
}

func (_this FoldResult) Get_() Data_FoldResult_ {
	return _this.Data_FoldResult_
}

type Data_FoldResult_ interface {
	isFoldResult()
}

type CompanionStruct_FoldResult_ struct {
}

var Companion_FoldResult_ = CompanionStruct_FoldResult_{}

type FoldResult_FoldOk struct {
	State RunState
}

func (FoldResult_FoldOk) isFoldResult() {}

func (CompanionStruct_FoldResult_) Create_FoldOk_(State RunState) FoldResult {
	return FoldResult{FoldResult_FoldOk{State}}
}

func (_this FoldResult) Is_FoldOk() bool {
	_, ok := _this.Get_().(FoldResult_FoldOk)
	return ok
}

type FoldResult_FoldInvalidState struct {
	RunId _dafny.Sequence
}

func (FoldResult_FoldInvalidState) isFoldResult() {}

func (CompanionStruct_FoldResult_) Create_FoldInvalidState_(RunId _dafny.Sequence) FoldResult {
	return FoldResult{FoldResult_FoldInvalidState{RunId}}
}

func (_this FoldResult) Is_FoldInvalidState() bool {
	_, ok := _this.Get_().(FoldResult_FoldInvalidState)
	return ok
}

type FoldResult_FoldIllegalMove struct {
	From RunState
	To   RunState
}

func (FoldResult_FoldIllegalMove) isFoldResult() {}

func (CompanionStruct_FoldResult_) Create_FoldIllegalMove_(From RunState, To RunState) FoldResult {
	return FoldResult{FoldResult_FoldIllegalMove{From, To}}
}

func (_this FoldResult) Is_FoldIllegalMove() bool {
	_, ok := _this.Get_().(FoldResult_FoldIllegalMove)
	return ok
}

func (CompanionStruct_FoldResult_) Default() FoldResult {
	return Companion_FoldResult_.Create_FoldOk_(Companion_RunState_.Default())
}

func (_this FoldResult) Dtor_state() RunState {
	return _this.Get_().(FoldResult_FoldOk).State
}

func (_this FoldResult) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(FoldResult_FoldInvalidState).RunId
}

func (_this FoldResult) Dtor_from() RunState {
	return _this.Get_().(FoldResult_FoldIllegalMove).From
}

func (_this FoldResult) Dtor_to() RunState {
	return _this.Get_().(FoldResult_FoldIllegalMove).To
}

func (_this FoldResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case FoldResult_FoldOk:
		{
			return "LifecycleModel.FoldResult.FoldOk" + "(" + _dafny.String(data.State) + ")"
		}
	case FoldResult_FoldInvalidState:
		{
			return "LifecycleModel.FoldResult.FoldInvalidState" + "(" + data.RunId.VerbatimString(true) + ")"
		}
	case FoldResult_FoldIllegalMove:
		{
			return "LifecycleModel.FoldResult.FoldIllegalMove" + "(" + _dafny.String(data.From) + ", " + _dafny.String(data.To) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this FoldResult) Equals(other FoldResult) bool {
	switch data1 := _this.Get_().(type) {
	case FoldResult_FoldOk:
		{
			data2, ok := other.Get_().(FoldResult_FoldOk)
			return ok && data1.State.Equals(data2.State)
		}
	case FoldResult_FoldInvalidState:
		{
			data2, ok := other.Get_().(FoldResult_FoldInvalidState)
			return ok && data1.RunId.Equals(data2.RunId)
		}
	case FoldResult_FoldIllegalMove:
		{
			data2, ok := other.Get_().(FoldResult_FoldIllegalMove)
			return ok && data1.From.Equals(data2.From) && data1.To.Equals(data2.To)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this FoldResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(FoldResult)
	return ok && _this.Equals(typed)
}

func Type_FoldResult_() _dafny.TypeDescriptor {
	return type_FoldResult_{}
}

type type_FoldResult_ struct {
}

func (_this type_FoldResult_) Default() interface{} {
	return Companion_FoldResult_.Default()
}

func (_this type_FoldResult_) String() string {
	return "LifecycleModel.FoldResult"
}
func (_this FoldResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = FoldResult{}

// End of datatype FoldResult
