// Package PolicyModel
// Dafny module PolicyModel compiled into Go

package PolicyModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype Outcome
type Outcome struct {
	Data_Outcome_
}

func (_this Outcome) Get_() Data_Outcome_ {
	return _this.Data_Outcome_
}

type Data_Outcome_ interface {
	isOutcome()
}

type CompanionStruct_Outcome_ struct {
}

var Companion_Outcome_ = CompanionStruct_Outcome_{}

type Outcome_DenyRule struct {
}

func (Outcome_DenyRule) isOutcome() {}

func (CompanionStruct_Outcome_) Create_DenyRule_() Outcome {
	return Outcome{Outcome_DenyRule{}}
}

func (_this Outcome) Is_DenyRule() bool {
	_, ok := _this.Get_().(Outcome_DenyRule)
	return ok
}

type Outcome_AskRule struct {
}

func (Outcome_AskRule) isOutcome() {}

func (CompanionStruct_Outcome_) Create_AskRule_() Outcome {
	return Outcome{Outcome_AskRule{}}
}

func (_this Outcome) Is_AskRule() bool {
	_, ok := _this.Get_().(Outcome_AskRule)
	return ok
}

type Outcome_AllowRule struct {
}

func (Outcome_AllowRule) isOutcome() {}

func (CompanionStruct_Outcome_) Create_AllowRule_() Outcome {
	return Outcome{Outcome_AllowRule{}}
}

func (_this Outcome) Is_AllowRule() bool {
	_, ok := _this.Get_().(Outcome_AllowRule)
	return ok
}

func (CompanionStruct_Outcome_) Default() Outcome {
	return Companion_Outcome_.Create_DenyRule_()
}

func (_ CompanionStruct_Outcome_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Outcome_.Create_DenyRule_(), true
		case 1:
			return Companion_Outcome_.Create_AskRule_(), true
		case 2:
			return Companion_Outcome_.Create_AllowRule_(), true
		default:
			return Outcome{}, false
		}
	}
}

func (_this Outcome) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Outcome_DenyRule:
		{
			return "PolicyModel.Outcome.DenyRule"
		}
	case Outcome_AskRule:
		{
			return "PolicyModel.Outcome.AskRule"
		}
	case Outcome_AllowRule:
		{
			return "PolicyModel.Outcome.AllowRule"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Outcome) Equals(other Outcome) bool {
	switch _this.Get_().(type) {
	case Outcome_DenyRule:
		{
			_, ok := other.Get_().(Outcome_DenyRule)
			return ok
		}
	case Outcome_AskRule:
		{
			_, ok := other.Get_().(Outcome_AskRule)
			return ok
		}
	case Outcome_AllowRule:
		{
			_, ok := other.Get_().(Outcome_AllowRule)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Outcome) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Outcome)
	return ok && _this.Equals(typed)
}

func Type_Outcome_() _dafny.TypeDescriptor {
	return type_Outcome_{}
}

type type_Outcome_ struct {
}

func (_this type_Outcome_) Default() interface{} {
	return Companion_Outcome_.Default()
}

func (_this type_Outcome_) String() string {
	return "PolicyModel.Outcome"
}
func (_this Outcome) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Outcome{}

// End of datatype Outcome

// Definition of datatype Summary
type Summary struct {
	Data_Summary_
}

func (_this Summary) Get_() Data_Summary_ {
	return _this.Data_Summary_
}

type Data_Summary_ interface {
	isSummary()
}

type CompanionStruct_Summary_ struct {
}

var Companion_Summary_ = CompanionStruct_Summary_{}

type Summary_NoRule struct {
}

func (Summary_NoRule) isSummary() {}

func (CompanionStruct_Summary_) Create_NoRule_() Summary {
	return Summary{Summary_NoRule{}}
}

func (_this Summary) Is_NoRule() bool {
	_, ok := _this.Get_().(Summary_NoRule)
	return ok
}

type Summary_DenyFound struct {
}

func (Summary_DenyFound) isSummary() {}

func (CompanionStruct_Summary_) Create_DenyFound_() Summary {
	return Summary{Summary_DenyFound{}}
}

func (_this Summary) Is_DenyFound() bool {
	_, ok := _this.Get_().(Summary_DenyFound)
	return ok
}

type Summary_AskFound struct {
}

func (Summary_AskFound) isSummary() {}

func (CompanionStruct_Summary_) Create_AskFound_() Summary {
	return Summary{Summary_AskFound{}}
}

func (_this Summary) Is_AskFound() bool {
	_, ok := _this.Get_().(Summary_AskFound)
	return ok
}

type Summary_AllowFound struct {
}

func (Summary_AllowFound) isSummary() {}

func (CompanionStruct_Summary_) Create_AllowFound_() Summary {
	return Summary{Summary_AllowFound{}}
}

func (_this Summary) Is_AllowFound() bool {
	_, ok := _this.Get_().(Summary_AllowFound)
	return ok
}

func (CompanionStruct_Summary_) Default() Summary {
	return Companion_Summary_.Create_NoRule_()
}

func (_ CompanionStruct_Summary_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Summary_.Create_NoRule_(), true
		case 1:
			return Companion_Summary_.Create_DenyFound_(), true
		case 2:
			return Companion_Summary_.Create_AskFound_(), true
		case 3:
			return Companion_Summary_.Create_AllowFound_(), true
		default:
			return Summary{}, false
		}
	}
}

func (_this Summary) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Summary_NoRule:
		{
			return "PolicyModel.Summary.NoRule"
		}
	case Summary_DenyFound:
		{
			return "PolicyModel.Summary.DenyFound"
		}
	case Summary_AskFound:
		{
			return "PolicyModel.Summary.AskFound"
		}
	case Summary_AllowFound:
		{
			return "PolicyModel.Summary.AllowFound"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Summary) Equals(other Summary) bool {
	switch _this.Get_().(type) {
	case Summary_NoRule:
		{
			_, ok := other.Get_().(Summary_NoRule)
			return ok
		}
	case Summary_DenyFound:
		{
			_, ok := other.Get_().(Summary_DenyFound)
			return ok
		}
	case Summary_AskFound:
		{
			_, ok := other.Get_().(Summary_AskFound)
			return ok
		}
	case Summary_AllowFound:
		{
			_, ok := other.Get_().(Summary_AllowFound)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Summary) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Summary)
	return ok && _this.Equals(typed)
}

func Type_Summary_() _dafny.TypeDescriptor {
	return type_Summary_{}
}

type type_Summary_ struct {
}

func (_this type_Summary_) Default() interface{} {
	return Companion_Summary_.Default()
}

func (_this type_Summary_) String() string {
	return "PolicyModel.Summary"
}
func (_this Summary) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Summary{}

// End of datatype Summary

// Definition of datatype BaseOutcome
type BaseOutcome struct {
	Data_BaseOutcome_
}

func (_this BaseOutcome) Get_() Data_BaseOutcome_ {
	return _this.Data_BaseOutcome_
}

type Data_BaseOutcome_ interface {
	isBaseOutcome()
}

type CompanionStruct_BaseOutcome_ struct {
}

var Companion_BaseOutcome_ = CompanionStruct_BaseOutcome_{}

type BaseOutcome_BaseDeny struct {
}

func (BaseOutcome_BaseDeny) isBaseOutcome() {}

func (CompanionStruct_BaseOutcome_) Create_BaseDeny_() BaseOutcome {
	return BaseOutcome{BaseOutcome_BaseDeny{}}
}

func (_this BaseOutcome) Is_BaseDeny() bool {
	_, ok := _this.Get_().(BaseOutcome_BaseDeny)
	return ok
}

type BaseOutcome_BaseAsk struct {
}

func (BaseOutcome_BaseAsk) isBaseOutcome() {}

func (CompanionStruct_BaseOutcome_) Create_BaseAsk_() BaseOutcome {
	return BaseOutcome{BaseOutcome_BaseAsk{}}
}

func (_this BaseOutcome) Is_BaseAsk() bool {
	_, ok := _this.Get_().(BaseOutcome_BaseAsk)
	return ok
}

type BaseOutcome_BaseAllow struct {
}

func (BaseOutcome_BaseAllow) isBaseOutcome() {}

func (CompanionStruct_BaseOutcome_) Create_BaseAllow_() BaseOutcome {
	return BaseOutcome{BaseOutcome_BaseAllow{}}
}

func (_this BaseOutcome) Is_BaseAllow() bool {
	_, ok := _this.Get_().(BaseOutcome_BaseAllow)
	return ok
}

func (CompanionStruct_BaseOutcome_) Default() BaseOutcome {
	return Companion_BaseOutcome_.Create_BaseDeny_()
}

func (_ CompanionStruct_BaseOutcome_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_BaseOutcome_.Create_BaseDeny_(), true
		case 1:
			return Companion_BaseOutcome_.Create_BaseAsk_(), true
		case 2:
			return Companion_BaseOutcome_.Create_BaseAllow_(), true
		default:
			return BaseOutcome{}, false
		}
	}
}

func (_this BaseOutcome) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case BaseOutcome_BaseDeny:
		{
			return "PolicyModel.BaseOutcome.BaseDeny"
		}
	case BaseOutcome_BaseAsk:
		{
			return "PolicyModel.BaseOutcome.BaseAsk"
		}
	case BaseOutcome_BaseAllow:
		{
			return "PolicyModel.BaseOutcome.BaseAllow"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this BaseOutcome) Equals(other BaseOutcome) bool {
	switch _this.Get_().(type) {
	case BaseOutcome_BaseDeny:
		{
			_, ok := other.Get_().(BaseOutcome_BaseDeny)
			return ok
		}
	case BaseOutcome_BaseAsk:
		{
			_, ok := other.Get_().(BaseOutcome_BaseAsk)
			return ok
		}
	case BaseOutcome_BaseAllow:
		{
			_, ok := other.Get_().(BaseOutcome_BaseAllow)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this BaseOutcome) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(BaseOutcome)
	return ok && _this.Equals(typed)
}

func Type_BaseOutcome_() _dafny.TypeDescriptor {
	return type_BaseOutcome_{}
}

type type_BaseOutcome_ struct {
}

func (_this type_BaseOutcome_) Default() interface{} {
	return Companion_BaseOutcome_.Default()
}

func (_this type_BaseOutcome_) String() string {
	return "PolicyModel.BaseOutcome"
}
func (_this BaseOutcome) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = BaseOutcome{}

// End of datatype BaseOutcome

// Definition of datatype EvalOutcome
type EvalOutcome struct {
	Data_EvalOutcome_
}

func (_this EvalOutcome) Get_() Data_EvalOutcome_ {
	return _this.Data_EvalOutcome_
}

type Data_EvalOutcome_ interface {
	isEvalOutcome()
}

type CompanionStruct_EvalOutcome_ struct {
}

var Companion_EvalOutcome_ = CompanionStruct_EvalOutcome_{}

type EvalOutcome_Denied struct {
}

func (EvalOutcome_Denied) isEvalOutcome() {}

func (CompanionStruct_EvalOutcome_) Create_Denied_() EvalOutcome {
	return EvalOutcome{EvalOutcome_Denied{}}
}

func (_this EvalOutcome) Is_Denied() bool {
	_, ok := _this.Get_().(EvalOutcome_Denied)
	return ok
}

type EvalOutcome_ApprovalRequired struct {
}

func (EvalOutcome_ApprovalRequired) isEvalOutcome() {}

func (CompanionStruct_EvalOutcome_) Create_ApprovalRequired_() EvalOutcome {
	return EvalOutcome{EvalOutcome_ApprovalRequired{}}
}

func (_this EvalOutcome) Is_ApprovalRequired() bool {
	_, ok := _this.Get_().(EvalOutcome_ApprovalRequired)
	return ok
}

type EvalOutcome_Approved struct {
}

func (EvalOutcome_Approved) isEvalOutcome() {}

func (CompanionStruct_EvalOutcome_) Create_Approved_() EvalOutcome {
	return EvalOutcome{EvalOutcome_Approved{}}
}

func (_this EvalOutcome) Is_Approved() bool {
	_, ok := _this.Get_().(EvalOutcome_Approved)
	return ok
}

func (CompanionStruct_EvalOutcome_) Default() EvalOutcome {
	return Companion_EvalOutcome_.Create_Denied_()
}

func (_ CompanionStruct_EvalOutcome_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_EvalOutcome_.Create_Denied_(), true
		case 1:
			return Companion_EvalOutcome_.Create_ApprovalRequired_(), true
		case 2:
			return Companion_EvalOutcome_.Create_Approved_(), true
		default:
			return EvalOutcome{}, false
		}
	}
}

func (_this EvalOutcome) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case EvalOutcome_Denied:
		{
			return "PolicyModel.EvalOutcome.Denied"
		}
	case EvalOutcome_ApprovalRequired:
		{
			return "PolicyModel.EvalOutcome.ApprovalRequired"
		}
	case EvalOutcome_Approved:
		{
			return "PolicyModel.EvalOutcome.Approved"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this EvalOutcome) Equals(other EvalOutcome) bool {
	switch _this.Get_().(type) {
	case EvalOutcome_Denied:
		{
			_, ok := other.Get_().(EvalOutcome_Denied)
			return ok
		}
	case EvalOutcome_ApprovalRequired:
		{
			_, ok := other.Get_().(EvalOutcome_ApprovalRequired)
			return ok
		}
	case EvalOutcome_Approved:
		{
			_, ok := other.Get_().(EvalOutcome_Approved)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this EvalOutcome) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(EvalOutcome)
	return ok && _this.Equals(typed)
}

func Type_EvalOutcome_() _dafny.TypeDescriptor {
	return type_EvalOutcome_{}
}

type type_EvalOutcome_ struct {
}

func (_this type_EvalOutcome_) Default() interface{} {
	return Companion_EvalOutcome_.Default()
}

func (_this type_EvalOutcome_) String() string {
	return "PolicyModel.EvalOutcome"
}
func (_this EvalOutcome) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = EvalOutcome{}

// End of datatype EvalOutcome

// Definition of datatype Rule
type Rule struct {
	Data_Rule_
}

func (_this Rule) Get_() Data_Rule_ {
	return _this.Data_Rule_
}

type Data_Rule_ interface {
	isRule()
}

type CompanionStruct_Rule_ struct {
}

var Companion_Rule_ = CompanionStruct_Rule_{}

type Rule_Rule struct {
	ActionMatches  bool
	PatternInvalid bool
	PatternMatches bool
	Outcome        Outcome
}

func (Rule_Rule) isRule() {}

func (CompanionStruct_Rule_) Create_Rule_(ActionMatches bool, PatternInvalid bool, PatternMatches bool, Outcome Outcome) Rule {
	return Rule{Rule_Rule{ActionMatches, PatternInvalid, PatternMatches, Outcome}}
}

func (_this Rule) Is_Rule() bool {
	_, ok := _this.Get_().(Rule_Rule)
	return ok
}

func (CompanionStruct_Rule_) Default() Rule {
	return Companion_Rule_.Create_Rule_(false, false, false, Companion_Outcome_.Default())
}

func (_this Rule) Dtor_actionMatches() bool {
	return _this.Get_().(Rule_Rule).ActionMatches
}

func (_this Rule) Dtor_patternInvalid() bool {
	return _this.Get_().(Rule_Rule).PatternInvalid
}

func (_this Rule) Dtor_patternMatches() bool {
	return _this.Get_().(Rule_Rule).PatternMatches
}

func (_this Rule) Dtor_outcome() Outcome {
	return _this.Get_().(Rule_Rule).Outcome
}

func (_this Rule) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Rule_Rule:
		{
			return "PolicyModel.Rule.Rule" + "(" + _dafny.String(data.ActionMatches) + ", " + _dafny.String(data.PatternInvalid) + ", " + _dafny.String(data.PatternMatches) + ", " + _dafny.String(data.Outcome) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Rule) Equals(other Rule) bool {
	switch data1 := _this.Get_().(type) {
	case Rule_Rule:
		{
			data2, ok := other.Get_().(Rule_Rule)
			return ok && data1.ActionMatches == data2.ActionMatches && data1.PatternInvalid == data2.PatternInvalid && data1.PatternMatches == data2.PatternMatches && data1.Outcome.Equals(data2.Outcome)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Rule) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Rule)
	return ok && _this.Equals(typed)
}

func Type_Rule_() _dafny.TypeDescriptor {
	return type_Rule_{}
}

type type_Rule_ struct {
}

func (_this type_Rule_) Default() interface{} {
	return Companion_Rule_.Default()
}

func (_this type_Rule_) String() string {
	return "PolicyModel.Rule"
}
func (_this Rule) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Rule{}

// End of datatype Rule

// Definition of datatype Policy
type Policy struct {
	Data_Policy_
}

func (_this Policy) Get_() Data_Policy_ {
	return _this.Data_Policy_
}

type Data_Policy_ interface {
	isPolicy()
}

type CompanionStruct_Policy_ struct {
}

var Companion_Policy_ = CompanionStruct_Policy_{}

type Policy_Policy struct {
	Rules          _dafny.Sequence
	DefaultOutcome Outcome
}

func (Policy_Policy) isPolicy() {}

func (CompanionStruct_Policy_) Create_Policy_(Rules _dafny.Sequence, DefaultOutcome Outcome) Policy {
	return Policy{Policy_Policy{Rules, DefaultOutcome}}
}

func (_this Policy) Is_Policy() bool {
	_, ok := _this.Get_().(Policy_Policy)
	return ok
}

func (CompanionStruct_Policy_) Default() Policy {
	return Companion_Policy_.Create_Policy_(_dafny.EmptySeq, Companion_Outcome_.Default())
}

func (_this Policy) Dtor_rules() _dafny.Sequence {
	return _this.Get_().(Policy_Policy).Rules
}

func (_this Policy) Dtor_defaultOutcome() Outcome {
	return _this.Get_().(Policy_Policy).DefaultOutcome
}

func (_this Policy) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Policy_Policy:
		{
			return "PolicyModel.Policy.Policy" + "(" + _dafny.String(data.Rules) + ", " + _dafny.String(data.DefaultOutcome) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Policy) Equals(other Policy) bool {
	switch data1 := _this.Get_().(type) {
	case Policy_Policy:
		{
			data2, ok := other.Get_().(Policy_Policy)
			return ok && data1.Rules.Equals(data2.Rules) && data1.DefaultOutcome.Equals(data2.DefaultOutcome)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Policy) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Policy)
	return ok && _this.Equals(typed)
}

func Type_Policy_() _dafny.TypeDescriptor {
	return type_Policy_{}
}

type type_Policy_ struct {
}

func (_this type_Policy_) Default() interface{} {
	return Companion_Policy_.Default()
}

func (_this type_Policy_) String() string {
	return "PolicyModel.Policy"
}
func (_this Policy) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Policy{}

// End of datatype Policy

// Definition of datatype Authority
type Authority struct {
	Data_Authority_
}

func (_this Authority) Get_() Data_Authority_ {
	return _this.Data_Authority_
}

type Data_Authority_ interface {
	isAuthority()
}

type CompanionStruct_Authority_ struct {
}

var Companion_Authority_ = CompanionStruct_Authority_{}

type Authority_Authority struct {
	BindingMatches        bool
	Complete              bool
	SameTenant            bool
	FreshGeneration       bool
	PolicyRevisionMatches bool
	DelegationSatisfied   bool
}

func (Authority_Authority) isAuthority() {}

func (CompanionStruct_Authority_) Create_Authority_(BindingMatches bool, Complete bool, SameTenant bool, FreshGeneration bool, PolicyRevisionMatches bool, DelegationSatisfied bool) Authority {
	return Authority{Authority_Authority{BindingMatches, Complete, SameTenant, FreshGeneration, PolicyRevisionMatches, DelegationSatisfied}}
}

func (_this Authority) Is_Authority() bool {
	_, ok := _this.Get_().(Authority_Authority)
	return ok
}

func (CompanionStruct_Authority_) Default() Authority {
	return Companion_Authority_.Create_Authority_(false, false, false, false, false, false)
}

func (_this Authority) Dtor_bindingMatches() bool {
	return _this.Get_().(Authority_Authority).BindingMatches
}

func (_this Authority) Dtor_complete() bool {
	return _this.Get_().(Authority_Authority).Complete
}

func (_this Authority) Dtor_sameTenant() bool {
	return _this.Get_().(Authority_Authority).SameTenant
}

func (_this Authority) Dtor_freshGeneration() bool {
	return _this.Get_().(Authority_Authority).FreshGeneration
}

func (_this Authority) Dtor_policyRevisionMatches() bool {
	return _this.Get_().(Authority_Authority).PolicyRevisionMatches
}

func (_this Authority) Dtor_delegationSatisfied() bool {
	return _this.Get_().(Authority_Authority).DelegationSatisfied
}

func (_this Authority) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Authority_Authority:
		{
			return "PolicyModel.Authority.Authority" + "(" + _dafny.String(data.BindingMatches) + ", " + _dafny.String(data.Complete) + ", " + _dafny.String(data.SameTenant) + ", " + _dafny.String(data.FreshGeneration) + ", " + _dafny.String(data.PolicyRevisionMatches) + ", " + _dafny.String(data.DelegationSatisfied) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Authority) Equals(other Authority) bool {
	switch data1 := _this.Get_().(type) {
	case Authority_Authority:
		{
			data2, ok := other.Get_().(Authority_Authority)
			return ok && data1.BindingMatches == data2.BindingMatches && data1.Complete == data2.Complete && data1.SameTenant == data2.SameTenant && data1.FreshGeneration == data2.FreshGeneration && data1.PolicyRevisionMatches == data2.PolicyRevisionMatches && data1.DelegationSatisfied == data2.DelegationSatisfied
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Authority) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Authority)
	return ok && _this.Equals(typed)
}

func Type_Authority_() _dafny.TypeDescriptor {
	return type_Authority_{}
}

type type_Authority_ struct {
}

func (_this type_Authority_) Default() interface{} {
	return Companion_Authority_.Default()
}

func (_this type_Authority_) String() string {
	return "PolicyModel.Authority"
}
func (_this Authority) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Authority{}

// End of datatype Authority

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

type Gate_PlanGate struct {
}

func (Gate_PlanGate) isGate() {}

func (CompanionStruct_Gate_) Create_PlanGate_() Gate {
	return Gate{Gate_PlanGate{}}
}

func (_this Gate) Is_PlanGate() bool {
	_, ok := _this.Get_().(Gate_PlanGate)
	return ok
}

type Gate_ActionGate struct {
}

func (Gate_ActionGate) isGate() {}

func (CompanionStruct_Gate_) Create_ActionGate_() Gate {
	return Gate{Gate_ActionGate{}}
}

func (_this Gate) Is_ActionGate() bool {
	_, ok := _this.Get_().(Gate_ActionGate)
	return ok
}

type Gate_IntegrationGate struct {
}

func (Gate_IntegrationGate) isGate() {}

func (CompanionStruct_Gate_) Create_IntegrationGate_() Gate {
	return Gate{Gate_IntegrationGate{}}
}

func (_this Gate) Is_IntegrationGate() bool {
	_, ok := _this.Get_().(Gate_IntegrationGate)
	return ok
}

type Gate_UnknownGate struct {
}

func (Gate_UnknownGate) isGate() {}

func (CompanionStruct_Gate_) Create_UnknownGate_() Gate {
	return Gate{Gate_UnknownGate{}}
}

func (_this Gate) Is_UnknownGate() bool {
	_, ok := _this.Get_().(Gate_UnknownGate)
	return ok
}

func (CompanionStruct_Gate_) Default() Gate {
	return Companion_Gate_.Create_PlanGate_()
}

func (_ CompanionStruct_Gate_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Gate_.Create_PlanGate_(), true
		case 1:
			return Companion_Gate_.Create_ActionGate_(), true
		case 2:
			return Companion_Gate_.Create_IntegrationGate_(), true
		case 3:
			return Companion_Gate_.Create_UnknownGate_(), true
		default:
			return Gate{}, false
		}
	}
}

func (_this Gate) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Gate_PlanGate:
		{
			return "PolicyModel.Gate.PlanGate"
		}
	case Gate_ActionGate:
		{
			return "PolicyModel.Gate.ActionGate"
		}
	case Gate_IntegrationGate:
		{
			return "PolicyModel.Gate.IntegrationGate"
		}
	case Gate_UnknownGate:
		{
			return "PolicyModel.Gate.UnknownGate"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Gate) Equals(other Gate) bool {
	switch _this.Get_().(type) {
	case Gate_PlanGate:
		{
			_, ok := other.Get_().(Gate_PlanGate)
			return ok
		}
	case Gate_ActionGate:
		{
			_, ok := other.Get_().(Gate_ActionGate)
			return ok
		}
	case Gate_IntegrationGate:
		{
			_, ok := other.Get_().(Gate_IntegrationGate)
			return ok
		}
	case Gate_UnknownGate:
		{
			_, ok := other.Get_().(Gate_UnknownGate)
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
	return "PolicyModel.Gate"
}
func (_this Gate) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Gate{}

// End of datatype Gate

// Definition of datatype Profile
type Profile struct {
	Data_Profile_
}

func (_this Profile) Get_() Data_Profile_ {
	return _this.Data_Profile_
}

type Data_Profile_ interface {
	isProfile()
}

type CompanionStruct_Profile_ struct {
}

var Companion_Profile_ = CompanionStruct_Profile_{}

type Profile_Solo struct {
}

func (Profile_Solo) isProfile() {}

func (CompanionStruct_Profile_) Create_Solo_() Profile {
	return Profile{Profile_Solo{}}
}

func (_this Profile) Is_Solo() bool {
	_, ok := _this.Get_().(Profile_Solo)
	return ok
}

type Profile_Shared struct {
}

func (Profile_Shared) isProfile() {}

func (CompanionStruct_Profile_) Create_Shared_() Profile {
	return Profile{Profile_Shared{}}
}

func (_this Profile) Is_Shared() bool {
	_, ok := _this.Get_().(Profile_Shared)
	return ok
}

type Profile_Regulated struct {
}

func (Profile_Regulated) isProfile() {}

func (CompanionStruct_Profile_) Create_Regulated_() Profile {
	return Profile{Profile_Regulated{}}
}

func (_this Profile) Is_Regulated() bool {
	_, ok := _this.Get_().(Profile_Regulated)
	return ok
}

type Profile_UnknownProfile struct {
}

func (Profile_UnknownProfile) isProfile() {}

func (CompanionStruct_Profile_) Create_UnknownProfile_() Profile {
	return Profile{Profile_UnknownProfile{}}
}

func (_this Profile) Is_UnknownProfile() bool {
	_, ok := _this.Get_().(Profile_UnknownProfile)
	return ok
}

func (CompanionStruct_Profile_) Default() Profile {
	return Companion_Profile_.Create_Solo_()
}

func (_ CompanionStruct_Profile_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Profile_.Create_Solo_(), true
		case 1:
			return Companion_Profile_.Create_Shared_(), true
		case 2:
			return Companion_Profile_.Create_Regulated_(), true
		case 3:
			return Companion_Profile_.Create_UnknownProfile_(), true
		default:
			return Profile{}, false
		}
	}
}

func (_this Profile) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Profile_Solo:
		{
			return "PolicyModel.Profile.Solo"
		}
	case Profile_Shared:
		{
			return "PolicyModel.Profile.Shared"
		}
	case Profile_Regulated:
		{
			return "PolicyModel.Profile.Regulated"
		}
	case Profile_UnknownProfile:
		{
			return "PolicyModel.Profile.UnknownProfile"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Profile) Equals(other Profile) bool {
	switch _this.Get_().(type) {
	case Profile_Solo:
		{
			_, ok := other.Get_().(Profile_Solo)
			return ok
		}
	case Profile_Shared:
		{
			_, ok := other.Get_().(Profile_Shared)
			return ok
		}
	case Profile_Regulated:
		{
			_, ok := other.Get_().(Profile_Regulated)
			return ok
		}
	case Profile_UnknownProfile:
		{
			_, ok := other.Get_().(Profile_UnknownProfile)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Profile) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Profile)
	return ok && _this.Equals(typed)
}

func Type_Profile_() _dafny.TypeDescriptor {
	return type_Profile_{}
}

type type_Profile_ struct {
}

func (_this type_Profile_) Default() interface{} {
	return Companion_Profile_.Default()
}

func (_this type_Profile_) String() string {
	return "PolicyModel.Profile"
}
func (_this Profile) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Profile{}

// End of datatype Profile

// Definition of datatype ApproverKind
type ApproverKind struct {
	Data_ApproverKind_
}

func (_this ApproverKind) Get_() Data_ApproverKind_ {
	return _this.Data_ApproverKind_
}

type Data_ApproverKind_ interface {
	isApproverKind()
}

type CompanionStruct_ApproverKind_ struct {
}

var Companion_ApproverKind_ = CompanionStruct_ApproverKind_{}

type ApproverKind_NoApprover struct {
}

func (ApproverKind_NoApprover) isApproverKind() {}

func (CompanionStruct_ApproverKind_) Create_NoApprover_() ApproverKind {
	return ApproverKind{ApproverKind_NoApprover{}}
}

func (_this ApproverKind) Is_NoApprover() bool {
	_, ok := _this.Get_().(ApproverKind_NoApprover)
	return ok
}

type ApproverKind_Person struct {
}

func (ApproverKind_Person) isApproverKind() {}

func (CompanionStruct_ApproverKind_) Create_Person_() ApproverKind {
	return ApproverKind{ApproverKind_Person{}}
}

func (_this ApproverKind) Is_Person() bool {
	_, ok := _this.Get_().(ApproverKind_Person)
	return ok
}

type ApproverKind_PolicyApprover struct {
}

func (ApproverKind_PolicyApprover) isApproverKind() {}

func (CompanionStruct_ApproverKind_) Create_PolicyApprover_() ApproverKind {
	return ApproverKind{ApproverKind_PolicyApprover{}}
}

func (_this ApproverKind) Is_PolicyApprover() bool {
	_, ok := _this.Get_().(ApproverKind_PolicyApprover)
	return ok
}

func (CompanionStruct_ApproverKind_) Default() ApproverKind {
	return Companion_ApproverKind_.Create_NoApprover_()
}

func (_ CompanionStruct_ApproverKind_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_ApproverKind_.Create_NoApprover_(), true
		case 1:
			return Companion_ApproverKind_.Create_Person_(), true
		case 2:
			return Companion_ApproverKind_.Create_PolicyApprover_(), true
		default:
			return ApproverKind{}, false
		}
	}
}

func (_this ApproverKind) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case ApproverKind_NoApprover:
		{
			return "PolicyModel.ApproverKind.NoApprover"
		}
	case ApproverKind_Person:
		{
			return "PolicyModel.ApproverKind.Person"
		}
	case ApproverKind_PolicyApprover:
		{
			return "PolicyModel.ApproverKind.PolicyApprover"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ApproverKind) Equals(other ApproverKind) bool {
	switch _this.Get_().(type) {
	case ApproverKind_NoApprover:
		{
			_, ok := other.Get_().(ApproverKind_NoApprover)
			return ok
		}
	case ApproverKind_Person:
		{
			_, ok := other.Get_().(ApproverKind_Person)
			return ok
		}
	case ApproverKind_PolicyApprover:
		{
			_, ok := other.Get_().(ApproverKind_PolicyApprover)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ApproverKind) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ApproverKind)
	return ok && _this.Equals(typed)
}

func Type_ApproverKind_() _dafny.TypeDescriptor {
	return type_ApproverKind_{}
}

type type_ApproverKind_ struct {
}

func (_this type_ApproverKind_) Default() interface{} {
	return Companion_ApproverKind_.Default()
}

func (_this type_ApproverKind_) String() string {
	return "PolicyModel.ApproverKind"
}
func (_this ApproverKind) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ApproverKind{}

// End of datatype ApproverKind

// Definition of datatype Approver
type Approver struct {
	Data_Approver_
}

func (_this Approver) Get_() Data_Approver_ {
	return _this.Data_Approver_
}

type Data_Approver_ interface {
	isApprover()
}

type CompanionStruct_Approver_ struct {
}

var Companion_Approver_ = CompanionStruct_Approver_{}

type Approver_Approver struct {
	Kind    ApproverKind
	Subject _dafny.Sequence
}

func (Approver_Approver) isApprover() {}

func (CompanionStruct_Approver_) Create_Approver_(Kind ApproverKind, Subject _dafny.Sequence) Approver {
	return Approver{Approver_Approver{Kind, Subject}}
}

func (_this Approver) Is_Approver() bool {
	_, ok := _this.Get_().(Approver_Approver)
	return ok
}

func (CompanionStruct_Approver_) Default() Approver {
	return Companion_Approver_.Create_Approver_(Companion_ApproverKind_.Default(), _dafny.EmptySeq)
}

func (_this Approver) Dtor_kind() ApproverKind {
	return _this.Get_().(Approver_Approver).Kind
}

func (_this Approver) Dtor_subject() _dafny.Sequence {
	return _this.Get_().(Approver_Approver).Subject
}

func (_this Approver) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Approver_Approver:
		{
			return "PolicyModel.Approver.Approver" + "(" + _dafny.String(data.Kind) + ", " + data.Subject.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Approver) Equals(other Approver) bool {
	switch data1 := _this.Get_().(type) {
	case Approver_Approver:
		{
			data2, ok := other.Get_().(Approver_Approver)
			return ok && data1.Kind.Equals(data2.Kind) && data1.Subject.Equals(data2.Subject)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Approver) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Approver)
	return ok && _this.Equals(typed)
}

func Type_Approver_() _dafny.TypeDescriptor {
	return type_Approver_{}
}

type type_Approver_ struct {
}

func (_this type_Approver_) Default() interface{} {
	return Companion_Approver_.Default()
}

func (_this type_Approver_) String() string {
	return "PolicyModel.Approver"
}
func (_this Approver) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Approver{}

// End of datatype Approver

// Definition of datatype Input
type Input struct {
	Data_Input_
}

func (_this Input) Get_() Data_Input_ {
	return _this.Data_Input_
}

type Data_Input_ interface {
	isInput()
}

type CompanionStruct_Input_ struct {
}

var Companion_Input_ = CompanionStruct_Input_{}

type Input_Input struct {
	Authority            Authority
	Policy               Policy
	Gate                 Gate
	Profile              Profile
	Privileged           bool
	PlanAutoApproveOptIn bool
	CriticReviewPassed   bool
	Requester            _dafny.Sequence
	Approver             Approver
}

func (Input_Input) isInput() {}

func (CompanionStruct_Input_) Create_Input_(Authority Authority, Policy Policy, Gate Gate, Profile Profile, Privileged bool, PlanAutoApproveOptIn bool, CriticReviewPassed bool, Requester _dafny.Sequence, Approver Approver) Input {
	return Input{Input_Input{Authority, Policy, Gate, Profile, Privileged, PlanAutoApproveOptIn, CriticReviewPassed, Requester, Approver}}
}

func (_this Input) Is_Input() bool {
	_, ok := _this.Get_().(Input_Input)
	return ok
}

func (CompanionStruct_Input_) Default() Input {
	return Companion_Input_.Create_Input_(Companion_Authority_.Default(), Companion_Policy_.Default(), Companion_Gate_.Default(), Companion_Profile_.Default(), false, false, false, _dafny.EmptySeq, Companion_Approver_.Default())
}

func (_this Input) Dtor_authority() Authority {
	return _this.Get_().(Input_Input).Authority
}

func (_this Input) Dtor_policy() Policy {
	return _this.Get_().(Input_Input).Policy
}

func (_this Input) Dtor_gate() Gate {
	return _this.Get_().(Input_Input).Gate
}

func (_this Input) Dtor_profile() Profile {
	return _this.Get_().(Input_Input).Profile
}

func (_this Input) Dtor_privileged() bool {
	return _this.Get_().(Input_Input).Privileged
}

func (_this Input) Dtor_planAutoApproveOptIn() bool {
	return _this.Get_().(Input_Input).PlanAutoApproveOptIn
}

func (_this Input) Dtor_criticReviewPassed() bool {
	return _this.Get_().(Input_Input).CriticReviewPassed
}

func (_this Input) Dtor_requester() _dafny.Sequence {
	return _this.Get_().(Input_Input).Requester
}

func (_this Input) Dtor_approver() Approver {
	return _this.Get_().(Input_Input).Approver
}

func (_this Input) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Input_Input:
		{
			return "PolicyModel.Input.Input" + "(" + _dafny.String(data.Authority) + ", " + _dafny.String(data.Policy) + ", " + _dafny.String(data.Gate) + ", " + _dafny.String(data.Profile) + ", " + _dafny.String(data.Privileged) + ", " + _dafny.String(data.PlanAutoApproveOptIn) + ", " + _dafny.String(data.CriticReviewPassed) + ", " + data.Requester.VerbatimString(true) + ", " + _dafny.String(data.Approver) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Input) Equals(other Input) bool {
	switch data1 := _this.Get_().(type) {
	case Input_Input:
		{
			data2, ok := other.Get_().(Input_Input)
			return ok && data1.Authority.Equals(data2.Authority) && data1.Policy.Equals(data2.Policy) && data1.Gate.Equals(data2.Gate) && data1.Profile.Equals(data2.Profile) && data1.Privileged == data2.Privileged && data1.PlanAutoApproveOptIn == data2.PlanAutoApproveOptIn && data1.CriticReviewPassed == data2.CriticReviewPassed && data1.Requester.Equals(data2.Requester) && data1.Approver.Equals(data2.Approver)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Input) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Input)
	return ok && _this.Equals(typed)
}

func Type_Input_() _dafny.TypeDescriptor {
	return type_Input_{}
}

type type_Input_ struct {
}

func (_this type_Input_) Default() interface{} {
	return Companion_Input_.Default()
}

func (_this type_Input_) String() string {
	return "PolicyModel.Input"
}
func (_this Input) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Input{}

// End of datatype Input
