// Package DecisionModel
// Dafny module DecisionModel compiled into Go

package DecisionModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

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
	return "DecisionModel.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) SameDigestSet(a _dafny.Set, b _dafny.Set) bool {
	return (a).Equals(b)
}
func (_static *CompanionStruct_Default___) PlanScopeMatches(decisionScope PlanScope, expectedScope PlanScope) bool {
	return ((((_dafny.Companion_Sequence_.Equal((decisionScope).Dtor_planDigest(), (expectedScope).Dtor_planDigest())) && (Companion_Default___.SameDigestSet((decisionScope).Dtor_criteria(), (expectedScope).Dtor_criteria()))) && (Companion_Default___.SameDigestSet((decisionScope).Dtor_holdouts(), (expectedScope).Dtor_holdouts()))) && ((decisionScope).Dtor_holdoutsValid())) && ((expectedScope).Dtor_holdoutsValid())
}
func (_static *CompanionStruct_Default___) ScopeMatches(gate Gate, decisionScope DecisionScope, expectedScope DecisionScope) bool {
	if (!((decisionScope).Dtor_present())) || (!((expectedScope).Dtor_present())) {
		return false
	} else {
		var _source0 Gate = gate
		_ = _source0
		{
			if _source0.Is_GatePlan() {
				return Companion_Default___.PlanScopeMatches((decisionScope).Dtor_plan(), (expectedScope).Dtor_plan())
			}
		}
		{
			if _source0.Is_GateAction() {
				return ((decisionScope).Dtor_action()).Equals((expectedScope).Dtor_action())
			}
		}
		{
			return ((decisionScope).Dtor_integration()).Equals((expectedScope).Dtor_integration())
		}
	}
}

// End of class Default__

// Definition of datatype Gate
type Gate struct {
	Data_Gate_
}

func (_this Gate) Get_() Data_Gate_ {
	return _this.Data_Gate_
}

type Data_Gate_ interface {
	isGate()
}

type CompanionStruct_Gate_ struct {
}

var Companion_Gate_ = CompanionStruct_Gate_{}

type Gate_GatePlan struct {
}

func (Gate_GatePlan) isGate() {}

func (CompanionStruct_Gate_) Create_GatePlan_() Gate {
	return Gate{Gate_GatePlan{}}
}

func (_this Gate) Is_GatePlan() bool {
	_, ok := _this.Get_().(Gate_GatePlan)
	return ok
}

type Gate_GateAction struct {
}

func (Gate_GateAction) isGate() {}

func (CompanionStruct_Gate_) Create_GateAction_() Gate {
	return Gate{Gate_GateAction{}}
}

func (_this Gate) Is_GateAction() bool {
	_, ok := _this.Get_().(Gate_GateAction)
	return ok
}

type Gate_GateIntegration struct {
}

func (Gate_GateIntegration) isGate() {}

func (CompanionStruct_Gate_) Create_GateIntegration_() Gate {
	return Gate{Gate_GateIntegration{}}
}

func (_this Gate) Is_GateIntegration() bool {
	_, ok := _this.Get_().(Gate_GateIntegration)
	return ok
}

func (CompanionStruct_Gate_) Default() Gate {
	return Companion_Gate_.Create_GatePlan_()
}

func (_ CompanionStruct_Gate_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Gate_.Create_GatePlan_(), true
		case 1:
			return Companion_Gate_.Create_GateAction_(), true
		case 2:
			return Companion_Gate_.Create_GateIntegration_(), true
		default:
			return Gate{}, false
		}
	}
}

func (_this Gate) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Gate_GatePlan:
		{
			return "DecisionModel.Gate.GatePlan"
		}
	case Gate_GateAction:
		{
			return "DecisionModel.Gate.GateAction"
		}
	case Gate_GateIntegration:
		{
			return "DecisionModel.Gate.GateIntegration"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Gate) Equals(other Gate) bool {
	switch _this.Get_().(type) {
	case Gate_GatePlan:
		{
			_, ok := other.Get_().(Gate_GatePlan)
			return ok
		}
	case Gate_GateAction:
		{
			_, ok := other.Get_().(Gate_GateAction)
			return ok
		}
	case Gate_GateIntegration:
		{
			_, ok := other.Get_().(Gate_GateIntegration)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Gate) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Gate)
	return ok && _this.Equals(typed)
}

func Type_Gate_() _dafny.TypeDescriptor {
	return type_Gate_{}
}

type type_Gate_ struct {
}

func (_this type_Gate_) Default() interface{} {
	return Companion_Gate_.Default()
}

func (_this type_Gate_) String() string {
	return "DecisionModel.Gate"
}
func (_this Gate) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Gate{}

// End of datatype Gate

// Definition of datatype PlanScope
type PlanScope struct {
	Data_PlanScope_
}

func (_this PlanScope) Get_() Data_PlanScope_ {
	return _this.Data_PlanScope_
}

type Data_PlanScope_ interface {
	isPlanScope()
}

type CompanionStruct_PlanScope_ struct {
}

var Companion_PlanScope_ = CompanionStruct_PlanScope_{}

type PlanScope_PlanScope struct {
	PlanDigest    _dafny.Sequence
	Criteria      _dafny.Set
	Holdouts      _dafny.Set
	HoldoutsValid bool
}

func (PlanScope_PlanScope) isPlanScope() {}

func (CompanionStruct_PlanScope_) Create_PlanScope_(PlanDigest _dafny.Sequence, Criteria _dafny.Set, Holdouts _dafny.Set, HoldoutsValid bool) PlanScope {
	return PlanScope{PlanScope_PlanScope{PlanDigest, Criteria, Holdouts, HoldoutsValid}}
}

func (_this PlanScope) Is_PlanScope() bool {
	_, ok := _this.Get_().(PlanScope_PlanScope)
	return ok
}

func (CompanionStruct_PlanScope_) Default() PlanScope {
	return Companion_PlanScope_.Create_PlanScope_(_dafny.EmptySeq, _dafny.EmptySet, _dafny.EmptySet, false)
}

func (_this PlanScope) Dtor_planDigest() _dafny.Sequence {
	return _this.Get_().(PlanScope_PlanScope).PlanDigest
}

func (_this PlanScope) Dtor_criteria() _dafny.Set {
	return _this.Get_().(PlanScope_PlanScope).Criteria
}

func (_this PlanScope) Dtor_holdouts() _dafny.Set {
	return _this.Get_().(PlanScope_PlanScope).Holdouts
}

func (_this PlanScope) Dtor_holdoutsValid() bool {
	return _this.Get_().(PlanScope_PlanScope).HoldoutsValid
}

func (_this PlanScope) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case PlanScope_PlanScope:
		{
			return "DecisionModel.PlanScope.PlanScope" + "(" + data.PlanDigest.VerbatimString(true) + ", " + _dafny.String(data.Criteria) + ", " + _dafny.String(data.Holdouts) + ", " + _dafny.String(data.HoldoutsValid) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this PlanScope) Equals(other PlanScope) bool {
	switch data1 := _this.Get_().(type) {
	case PlanScope_PlanScope:
		{
			data2, ok := other.Get_().(PlanScope_PlanScope)
			return ok && data1.PlanDigest.Equals(data2.PlanDigest) && data1.Criteria.Equals(data2.Criteria) && data1.Holdouts.Equals(data2.Holdouts) && data1.HoldoutsValid == data2.HoldoutsValid
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this PlanScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(PlanScope)
	return ok && _this.Equals(typed)
}

func Type_PlanScope_() _dafny.TypeDescriptor {
	return type_PlanScope_{}
}

type type_PlanScope_ struct {
}

func (_this type_PlanScope_) Default() interface{} {
	return Companion_PlanScope_.Default()
}

func (_this type_PlanScope_) String() string {
	return "DecisionModel.PlanScope"
}
func (_this PlanScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = PlanScope{}

// End of datatype PlanScope

// Definition of datatype ActionScope
type ActionScope struct {
	Data_ActionScope_
}

func (_this ActionScope) Get_() Data_ActionScope_ {
	return _this.Data_ActionScope_
}

type Data_ActionScope_ interface {
	isActionScope()
}

type CompanionStruct_ActionScope_ struct {
}

var Companion_ActionScope_ = CompanionStruct_ActionScope_{}

type ActionScope_ActionScope struct {
	Action          _dafny.Sequence
	ResourceId      _dafny.Sequence
	OperationId     _dafny.Sequence
	ArgumentsDigest _dafny.Sequence
}

func (ActionScope_ActionScope) isActionScope() {}

func (CompanionStruct_ActionScope_) Create_ActionScope_(Action _dafny.Sequence, ResourceId _dafny.Sequence, OperationId _dafny.Sequence, ArgumentsDigest _dafny.Sequence) ActionScope {
	return ActionScope{ActionScope_ActionScope{Action, ResourceId, OperationId, ArgumentsDigest}}
}

func (_this ActionScope) Is_ActionScope() bool {
	_, ok := _this.Get_().(ActionScope_ActionScope)
	return ok
}

func (CompanionStruct_ActionScope_) Default() ActionScope {
	return Companion_ActionScope_.Create_ActionScope_(_dafny.EmptySeq, _dafny.EmptySeq, _dafny.EmptySeq, _dafny.EmptySeq)
}

func (_this ActionScope) Dtor_action() _dafny.Sequence {
	return _this.Get_().(ActionScope_ActionScope).Action
}

func (_this ActionScope) Dtor_resourceId() _dafny.Sequence {
	return _this.Get_().(ActionScope_ActionScope).ResourceId
}

func (_this ActionScope) Dtor_operationId() _dafny.Sequence {
	return _this.Get_().(ActionScope_ActionScope).OperationId
}

func (_this ActionScope) Dtor_argumentsDigest() _dafny.Sequence {
	return _this.Get_().(ActionScope_ActionScope).ArgumentsDigest
}

func (_this ActionScope) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ActionScope_ActionScope:
		{
			return "DecisionModel.ActionScope.ActionScope" + "(" + data.Action.VerbatimString(true) + ", " + data.ResourceId.VerbatimString(true) + ", " + data.OperationId.VerbatimString(true) + ", " + data.ArgumentsDigest.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ActionScope) Equals(other ActionScope) bool {
	switch data1 := _this.Get_().(type) {
	case ActionScope_ActionScope:
		{
			data2, ok := other.Get_().(ActionScope_ActionScope)
			return ok && data1.Action.Equals(data2.Action) && data1.ResourceId.Equals(data2.ResourceId) && data1.OperationId.Equals(data2.OperationId) && data1.ArgumentsDigest.Equals(data2.ArgumentsDigest)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ActionScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ActionScope)
	return ok && _this.Equals(typed)
}

func Type_ActionScope_() _dafny.TypeDescriptor {
	return type_ActionScope_{}
}

type type_ActionScope_ struct {
}

func (_this type_ActionScope_) Default() interface{} {
	return Companion_ActionScope_.Default()
}

func (_this type_ActionScope_) String() string {
	return "DecisionModel.ActionScope"
}
func (_this ActionScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ActionScope{}

// End of datatype ActionScope

// Definition of datatype IntegrationScope
type IntegrationScope struct {
	Data_IntegrationScope_
}

func (_this IntegrationScope) Get_() Data_IntegrationScope_ {
	return _this.Data_IntegrationScope_
}

type Data_IntegrationScope_ interface {
	isIntegrationScope()
}

type CompanionStruct_IntegrationScope_ struct {
}

var Companion_IntegrationScope_ = CompanionStruct_IntegrationScope_{}

type IntegrationScope_IntegrationScope struct {
	RepositoryId  _dafny.Sequence
	TargetRef     _dafny.Sequence
	BaseRevision  _dafny.Sequence
	CandidateTree _dafny.Sequence
}

func (IntegrationScope_IntegrationScope) isIntegrationScope() {}

func (CompanionStruct_IntegrationScope_) Create_IntegrationScope_(RepositoryId _dafny.Sequence, TargetRef _dafny.Sequence, BaseRevision _dafny.Sequence, CandidateTree _dafny.Sequence) IntegrationScope {
	return IntegrationScope{IntegrationScope_IntegrationScope{RepositoryId, TargetRef, BaseRevision, CandidateTree}}
}

func (_this IntegrationScope) Is_IntegrationScope() bool {
	_, ok := _this.Get_().(IntegrationScope_IntegrationScope)
	return ok
}

func (CompanionStruct_IntegrationScope_) Default() IntegrationScope {
	return Companion_IntegrationScope_.Create_IntegrationScope_(_dafny.EmptySeq, _dafny.EmptySeq, _dafny.EmptySeq, _dafny.EmptySeq)
}

func (_this IntegrationScope) Dtor_repositoryId() _dafny.Sequence {
	return _this.Get_().(IntegrationScope_IntegrationScope).RepositoryId
}

func (_this IntegrationScope) Dtor_targetRef() _dafny.Sequence {
	return _this.Get_().(IntegrationScope_IntegrationScope).TargetRef
}

func (_this IntegrationScope) Dtor_baseRevision() _dafny.Sequence {
	return _this.Get_().(IntegrationScope_IntegrationScope).BaseRevision
}

func (_this IntegrationScope) Dtor_candidateTree() _dafny.Sequence {
	return _this.Get_().(IntegrationScope_IntegrationScope).CandidateTree
}

func (_this IntegrationScope) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case IntegrationScope_IntegrationScope:
		{
			return "DecisionModel.IntegrationScope.IntegrationScope" + "(" + data.RepositoryId.VerbatimString(true) + ", " + data.TargetRef.VerbatimString(true) + ", " + data.BaseRevision.VerbatimString(true) + ", " + data.CandidateTree.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this IntegrationScope) Equals(other IntegrationScope) bool {
	switch data1 := _this.Get_().(type) {
	case IntegrationScope_IntegrationScope:
		{
			data2, ok := other.Get_().(IntegrationScope_IntegrationScope)
			return ok && data1.RepositoryId.Equals(data2.RepositoryId) && data1.TargetRef.Equals(data2.TargetRef) && data1.BaseRevision.Equals(data2.BaseRevision) && data1.CandidateTree.Equals(data2.CandidateTree)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this IntegrationScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(IntegrationScope)
	return ok && _this.Equals(typed)
}

func Type_IntegrationScope_() _dafny.TypeDescriptor {
	return type_IntegrationScope_{}
}

type type_IntegrationScope_ struct {
}

func (_this type_IntegrationScope_) Default() interface{} {
	return Companion_IntegrationScope_.Default()
}

func (_this type_IntegrationScope_) String() string {
	return "DecisionModel.IntegrationScope"
}
func (_this IntegrationScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = IntegrationScope{}

// End of datatype IntegrationScope

// Definition of datatype DecisionScope
type DecisionScope struct {
	Data_DecisionScope_
}

func (_this DecisionScope) Get_() Data_DecisionScope_ {
	return _this.Data_DecisionScope_
}

type Data_DecisionScope_ interface {
	isDecisionScope()
}

type CompanionStruct_DecisionScope_ struct {
}

var Companion_DecisionScope_ = CompanionStruct_DecisionScope_{}

type DecisionScope_DecisionScope struct {
	Present     bool
	Plan        PlanScope
	Action      ActionScope
	Integration IntegrationScope
}

func (DecisionScope_DecisionScope) isDecisionScope() {}

func (CompanionStruct_DecisionScope_) Create_DecisionScope_(Present bool, Plan PlanScope, Action ActionScope, Integration IntegrationScope) DecisionScope {
	return DecisionScope{DecisionScope_DecisionScope{Present, Plan, Action, Integration}}
}

func (_this DecisionScope) Is_DecisionScope() bool {
	_, ok := _this.Get_().(DecisionScope_DecisionScope)
	return ok
}

func (CompanionStruct_DecisionScope_) Default() DecisionScope {
	return Companion_DecisionScope_.Create_DecisionScope_(false, Companion_PlanScope_.Default(), Companion_ActionScope_.Default(), Companion_IntegrationScope_.Default())
}

func (_this DecisionScope) Dtor_present() bool {
	return _this.Get_().(DecisionScope_DecisionScope).Present
}

func (_this DecisionScope) Dtor_plan() PlanScope {
	return _this.Get_().(DecisionScope_DecisionScope).Plan
}

func (_this DecisionScope) Dtor_action() ActionScope {
	return _this.Get_().(DecisionScope_DecisionScope).Action
}

func (_this DecisionScope) Dtor_integration() IntegrationScope {
	return _this.Get_().(DecisionScope_DecisionScope).Integration
}

func (_this DecisionScope) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case DecisionScope_DecisionScope:
		{
			return "DecisionModel.DecisionScope.DecisionScope" + "(" + _dafny.String(data.Present) + ", " + _dafny.String(data.Plan) + ", " + _dafny.String(data.Action) + ", " + _dafny.String(data.Integration) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this DecisionScope) Equals(other DecisionScope) bool {
	switch data1 := _this.Get_().(type) {
	case DecisionScope_DecisionScope:
		{
			data2, ok := other.Get_().(DecisionScope_DecisionScope)
			return ok && data1.Present == data2.Present && data1.Plan.Equals(data2.Plan) && data1.Action.Equals(data2.Action) && data1.Integration.Equals(data2.Integration)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this DecisionScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(DecisionScope)
	return ok && _this.Equals(typed)
}

func Type_DecisionScope_() _dafny.TypeDescriptor {
	return type_DecisionScope_{}
}

type type_DecisionScope_ struct {
}

func (_this type_DecisionScope_) Default() interface{} {
	return Companion_DecisionScope_.Default()
}

func (_this type_DecisionScope_) String() string {
	return "DecisionModel.DecisionScope"
}
func (_this DecisionScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = DecisionScope{}

// End of datatype DecisionScope

// Definition of datatype ConsumeResult
type ConsumeResult struct {
	Data_ConsumeResult_
}

func (_this ConsumeResult) Get_() Data_ConsumeResult_ {
	return _this.Data_ConsumeResult_
}

type Data_ConsumeResult_ interface {
	isConsumeResult()
}

type CompanionStruct_ConsumeResult_ struct {
}

var Companion_ConsumeResult_ = CompanionStruct_ConsumeResult_{}

type ConsumeResult_ConsumeAllowed struct {
}

func (ConsumeResult_ConsumeAllowed) isConsumeResult() {}

func (CompanionStruct_ConsumeResult_) Create_ConsumeAllowed_() ConsumeResult {
	return ConsumeResult{ConsumeResult_ConsumeAllowed{}}
}

func (_this ConsumeResult) Is_ConsumeAllowed() bool {
	_, ok := _this.Get_().(ConsumeResult_ConsumeAllowed)
	return ok
}

type ConsumeResult_ScopeMismatch struct {
}

func (ConsumeResult_ScopeMismatch) isConsumeResult() {}

func (CompanionStruct_ConsumeResult_) Create_ScopeMismatch_() ConsumeResult {
	return ConsumeResult{ConsumeResult_ScopeMismatch{}}
}

func (_this ConsumeResult) Is_ScopeMismatch() bool {
	_, ok := _this.Get_().(ConsumeResult_ScopeMismatch)
	return ok
}

type ConsumeResult_AlreadyConsumed struct {
}

func (ConsumeResult_AlreadyConsumed) isConsumeResult() {}

func (CompanionStruct_ConsumeResult_) Create_AlreadyConsumed_() ConsumeResult {
	return ConsumeResult{ConsumeResult_AlreadyConsumed{}}
}

func (_this ConsumeResult) Is_AlreadyConsumed() bool {
	_, ok := _this.Get_().(ConsumeResult_AlreadyConsumed)
	return ok
}

func (CompanionStruct_ConsumeResult_) Default() ConsumeResult {
	return Companion_ConsumeResult_.Create_ConsumeAllowed_()
}

func (_ CompanionStruct_ConsumeResult_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_ConsumeResult_.Create_ConsumeAllowed_(), true
		case 1:
			return Companion_ConsumeResult_.Create_ScopeMismatch_(), true
		case 2:
			return Companion_ConsumeResult_.Create_AlreadyConsumed_(), true
		default:
			return ConsumeResult{}, false
		}
	}
}

func (_this ConsumeResult) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case ConsumeResult_ConsumeAllowed:
		{
			return "DecisionModel.ConsumeResult.ConsumeAllowed"
		}
	case ConsumeResult_ScopeMismatch:
		{
			return "DecisionModel.ConsumeResult.ScopeMismatch"
		}
	case ConsumeResult_AlreadyConsumed:
		{
			return "DecisionModel.ConsumeResult.AlreadyConsumed"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ConsumeResult) Equals(other ConsumeResult) bool {
	switch _this.Get_().(type) {
	case ConsumeResult_ConsumeAllowed:
		{
			_, ok := other.Get_().(ConsumeResult_ConsumeAllowed)
			return ok
		}
	case ConsumeResult_ScopeMismatch:
		{
			_, ok := other.Get_().(ConsumeResult_ScopeMismatch)
			return ok
		}
	case ConsumeResult_AlreadyConsumed:
		{
			_, ok := other.Get_().(ConsumeResult_AlreadyConsumed)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ConsumeResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ConsumeResult)
	return ok && _this.Equals(typed)
}

func Type_ConsumeResult_() _dafny.TypeDescriptor {
	return type_ConsumeResult_{}
}

type type_ConsumeResult_ struct {
}

func (_this type_ConsumeResult_) Default() interface{} {
	return Companion_ConsumeResult_.Default()
}

func (_this type_ConsumeResult_) String() string {
	return "DecisionModel.ConsumeResult"
}
func (_this ConsumeResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ConsumeResult{}

// End of datatype ConsumeResult
