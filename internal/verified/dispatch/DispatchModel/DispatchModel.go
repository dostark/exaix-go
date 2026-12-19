// Package DispatchModel
// Dafny module DispatchModel compiled into Go

package DispatchModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype Purpose
type Purpose struct {
	Data_Purpose_
}

func (_this Purpose) Get_() Data_Purpose_ {
	return _this.Data_Purpose_
}

type Data_Purpose_ interface {
	isPurpose()
}

type CompanionStruct_Purpose_ struct {
}

var Companion_Purpose_ = CompanionStruct_Purpose_{}

type Purpose_Implementer struct {
}

func (Purpose_Implementer) isPurpose() {}

func (CompanionStruct_Purpose_) Create_Implementer_() Purpose {
	return Purpose{Purpose_Implementer{}}
}

func (_this Purpose) Is_Implementer() bool {
	_, ok := _this.Get_().(Purpose_Implementer)
	return ok
}

type Purpose_OtherWork struct {
}

func (Purpose_OtherWork) isPurpose() {}

func (CompanionStruct_Purpose_) Create_OtherWork_() Purpose {
	return Purpose{Purpose_OtherWork{}}
}

func (_this Purpose) Is_OtherWork() bool {
	_, ok := _this.Get_().(Purpose_OtherWork)
	return ok
}

func (CompanionStruct_Purpose_) Default() Purpose {
	return Companion_Purpose_.Create_Implementer_()
}

func (_ CompanionStruct_Purpose_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Purpose_.Create_Implementer_(), true
		case 1:
			return Companion_Purpose_.Create_OtherWork_(), true
		default:
			return Purpose{}, false
		}
	}
}

func (_this Purpose) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Purpose_Implementer:
		{
			return "DispatchModel.Purpose.Implementer"
		}
	case Purpose_OtherWork:
		{
			return "DispatchModel.Purpose.OtherWork"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Purpose) Equals(other Purpose) bool {
	switch _this.Get_().(type) {
	case Purpose_Implementer:
		{
			_, ok := other.Get_().(Purpose_Implementer)
			return ok
		}
	case Purpose_OtherWork:
		{
			_, ok := other.Get_().(Purpose_OtherWork)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Purpose) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Purpose)
	return ok && _this.Equals(typed)
}

func Type_Purpose_() _dafny.TypeDescriptor {
	return type_Purpose_{}
}

type type_Purpose_ struct {
}

func (_this type_Purpose_) Default() interface{} {
	return Companion_Purpose_.Default()
}

func (_this type_Purpose_) String() string {
	return "DispatchModel.Purpose"
}
func (_this Purpose) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Purpose{}

// End of datatype Purpose

// Definition of datatype Deliverable
type Deliverable struct {
	Data_Deliverable_
}

func (_this Deliverable) Get_() Data_Deliverable_ {
	return _this.Data_Deliverable_
}

type Data_Deliverable_ interface {
	isDeliverable()
}

type CompanionStruct_Deliverable_ struct {
}

var Companion_Deliverable_ = CompanionStruct_Deliverable_{}

type Deliverable_CodeChange struct {
}

func (Deliverable_CodeChange) isDeliverable() {}

func (CompanionStruct_Deliverable_) Create_CodeChange_() Deliverable {
	return Deliverable{Deliverable_CodeChange{}}
}

func (_this Deliverable) Is_CodeChange() bool {
	_, ok := _this.Get_().(Deliverable_CodeChange)
	return ok
}

type Deliverable_OtherDeliverable struct {
}

func (Deliverable_OtherDeliverable) isDeliverable() {}

func (CompanionStruct_Deliverable_) Create_OtherDeliverable_() Deliverable {
	return Deliverable{Deliverable_OtherDeliverable{}}
}

func (_this Deliverable) Is_OtherDeliverable() bool {
	_, ok := _this.Get_().(Deliverable_OtherDeliverable)
	return ok
}

type Deliverable_InvalidDeliverable struct {
}

func (Deliverable_InvalidDeliverable) isDeliverable() {}

func (CompanionStruct_Deliverable_) Create_InvalidDeliverable_() Deliverable {
	return Deliverable{Deliverable_InvalidDeliverable{}}
}

func (_this Deliverable) Is_InvalidDeliverable() bool {
	_, ok := _this.Get_().(Deliverable_InvalidDeliverable)
	return ok
}

func (CompanionStruct_Deliverable_) Default() Deliverable {
	return Companion_Deliverable_.Create_CodeChange_()
}

func (_ CompanionStruct_Deliverable_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_Deliverable_.Create_CodeChange_(), true
		case 1:
			return Companion_Deliverable_.Create_OtherDeliverable_(), true
		case 2:
			return Companion_Deliverable_.Create_InvalidDeliverable_(), true
		default:
			return Deliverable{}, false
		}
	}
}

func (_this Deliverable) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case Deliverable_CodeChange:
		{
			return "DispatchModel.Deliverable.CodeChange"
		}
	case Deliverable_OtherDeliverable:
		{
			return "DispatchModel.Deliverable.OtherDeliverable"
		}
	case Deliverable_InvalidDeliverable:
		{
			return "DispatchModel.Deliverable.InvalidDeliverable"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Deliverable) Equals(other Deliverable) bool {
	switch _this.Get_().(type) {
	case Deliverable_CodeChange:
		{
			_, ok := other.Get_().(Deliverable_CodeChange)
			return ok
		}
	case Deliverable_OtherDeliverable:
		{
			_, ok := other.Get_().(Deliverable_OtherDeliverable)
			return ok
		}
	case Deliverable_InvalidDeliverable:
		{
			_, ok := other.Get_().(Deliverable_InvalidDeliverable)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Deliverable) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Deliverable)
	return ok && _this.Equals(typed)
}

func Type_Deliverable_() _dafny.TypeDescriptor {
	return type_Deliverable_{}
}

type type_Deliverable_ struct {
}

func (_this type_Deliverable_) Default() interface{} {
	return Companion_Deliverable_.Default()
}

func (_this type_Deliverable_) String() string {
	return "DispatchModel.Deliverable"
}
func (_this Deliverable) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Deliverable{}

// End of datatype Deliverable

// Definition of datatype PolicyEval
type PolicyEval struct {
	Data_PolicyEval_
}

func (_this PolicyEval) Get_() Data_PolicyEval_ {
	return _this.Data_PolicyEval_
}

type Data_PolicyEval_ interface {
	isPolicyEval()
}

type CompanionStruct_PolicyEval_ struct {
}

var Companion_PolicyEval_ = CompanionStruct_PolicyEval_{}

type PolicyEval_PDenied struct {
}

func (PolicyEval_PDenied) isPolicyEval() {}

func (CompanionStruct_PolicyEval_) Create_PDenied_() PolicyEval {
	return PolicyEval{PolicyEval_PDenied{}}
}

func (_this PolicyEval) Is_PDenied() bool {
	_, ok := _this.Get_().(PolicyEval_PDenied)
	return ok
}

type PolicyEval_PApprovalRequired struct {
}

func (PolicyEval_PApprovalRequired) isPolicyEval() {}

func (CompanionStruct_PolicyEval_) Create_PApprovalRequired_() PolicyEval {
	return PolicyEval{PolicyEval_PApprovalRequired{}}
}

func (_this PolicyEval) Is_PApprovalRequired() bool {
	_, ok := _this.Get_().(PolicyEval_PApprovalRequired)
	return ok
}

type PolicyEval_PApproved struct {
}

func (PolicyEval_PApproved) isPolicyEval() {}

func (CompanionStruct_PolicyEval_) Create_PApproved_() PolicyEval {
	return PolicyEval{PolicyEval_PApproved{}}
}

func (_this PolicyEval) Is_PApproved() bool {
	_, ok := _this.Get_().(PolicyEval_PApproved)
	return ok
}

func (CompanionStruct_PolicyEval_) Default() PolicyEval {
	return Companion_PolicyEval_.Create_PDenied_()
}

func (_ CompanionStruct_PolicyEval_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_PolicyEval_.Create_PDenied_(), true
		case 1:
			return Companion_PolicyEval_.Create_PApprovalRequired_(), true
		case 2:
			return Companion_PolicyEval_.Create_PApproved_(), true
		default:
			return PolicyEval{}, false
		}
	}
}

func (_this PolicyEval) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case PolicyEval_PDenied:
		{
			return "DispatchModel.PolicyEval.PDenied"
		}
	case PolicyEval_PApprovalRequired:
		{
			return "DispatchModel.PolicyEval.PApprovalRequired"
		}
	case PolicyEval_PApproved:
		{
			return "DispatchModel.PolicyEval.PApproved"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this PolicyEval) Equals(other PolicyEval) bool {
	switch _this.Get_().(type) {
	case PolicyEval_PDenied:
		{
			_, ok := other.Get_().(PolicyEval_PDenied)
			return ok
		}
	case PolicyEval_PApprovalRequired:
		{
			_, ok := other.Get_().(PolicyEval_PApprovalRequired)
			return ok
		}
	case PolicyEval_PApproved:
		{
			_, ok := other.Get_().(PolicyEval_PApproved)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this PolicyEval) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(PolicyEval)
	return ok && _this.Equals(typed)
}

func Type_PolicyEval_() _dafny.TypeDescriptor {
	return type_PolicyEval_{}
}

type type_PolicyEval_ struct {
}

func (_this type_PolicyEval_) Default() interface{} {
	return Companion_PolicyEval_.Default()
}

func (_this type_PolicyEval_) String() string {
	return "DispatchModel.PolicyEval"
}
func (_this PolicyEval) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = PolicyEval{}

// End of datatype PolicyEval

// Definition of datatype BudgetScope
type BudgetScope struct {
	Data_BudgetScope_
}

func (_this BudgetScope) Get_() Data_BudgetScope_ {
	return _this.Data_BudgetScope_
}

type Data_BudgetScope_ interface {
	isBudgetScope()
}

type CompanionStruct_BudgetScope_ struct {
}

var Companion_BudgetScope_ = CompanionStruct_BudgetScope_{}

type BudgetScope_RunScope struct {
}

func (BudgetScope_RunScope) isBudgetScope() {}

func (CompanionStruct_BudgetScope_) Create_RunScope_() BudgetScope {
	return BudgetScope{BudgetScope_RunScope{}}
}

func (_this BudgetScope) Is_RunScope() bool {
	_, ok := _this.Get_().(BudgetScope_RunScope)
	return ok
}

type BudgetScope_RepoScope struct {
}

func (BudgetScope_RepoScope) isBudgetScope() {}

func (CompanionStruct_BudgetScope_) Create_RepoScope_() BudgetScope {
	return BudgetScope{BudgetScope_RepoScope{}}
}

func (_this BudgetScope) Is_RepoScope() bool {
	_, ok := _this.Get_().(BudgetScope_RepoScope)
	return ok
}

type BudgetScope_DailyScope struct {
}

func (BudgetScope_DailyScope) isBudgetScope() {}

func (CompanionStruct_BudgetScope_) Create_DailyScope_() BudgetScope {
	return BudgetScope{BudgetScope_DailyScope{}}
}

func (_this BudgetScope) Is_DailyScope() bool {
	_, ok := _this.Get_().(BudgetScope_DailyScope)
	return ok
}

func (CompanionStruct_BudgetScope_) Default() BudgetScope {
	return Companion_BudgetScope_.Create_RunScope_()
}

func (_ CompanionStruct_BudgetScope_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_BudgetScope_.Create_RunScope_(), true
		case 1:
			return Companion_BudgetScope_.Create_RepoScope_(), true
		case 2:
			return Companion_BudgetScope_.Create_DailyScope_(), true
		default:
			return BudgetScope{}, false
		}
	}
}

func (_this BudgetScope) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case BudgetScope_RunScope:
		{
			return "DispatchModel.BudgetScope.RunScope"
		}
	case BudgetScope_RepoScope:
		{
			return "DispatchModel.BudgetScope.RepoScope"
		}
	case BudgetScope_DailyScope:
		{
			return "DispatchModel.BudgetScope.DailyScope"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this BudgetScope) Equals(other BudgetScope) bool {
	switch _this.Get_().(type) {
	case BudgetScope_RunScope:
		{
			_, ok := other.Get_().(BudgetScope_RunScope)
			return ok
		}
	case BudgetScope_RepoScope:
		{
			_, ok := other.Get_().(BudgetScope_RepoScope)
			return ok
		}
	case BudgetScope_DailyScope:
		{
			_, ok := other.Get_().(BudgetScope_DailyScope)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this BudgetScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(BudgetScope)
	return ok && _this.Equals(typed)
}

func Type_BudgetScope_() _dafny.TypeDescriptor {
	return type_BudgetScope_{}
}

type type_BudgetScope_ struct {
}

func (_this type_BudgetScope_) Default() interface{} {
	return Companion_BudgetScope_.Default()
}

func (_this type_BudgetScope_) String() string {
	return "DispatchModel.BudgetScope"
}
func (_this BudgetScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = BudgetScope{}

// End of datatype BudgetScope

// Definition of datatype OptScope
type OptScope struct {
	Data_OptScope_
}

func (_this OptScope) Get_() Data_OptScope_ {
	return _this.Data_OptScope_
}

type Data_OptScope_ interface {
	isOptScope()
}

type CompanionStruct_OptScope_ struct {
}

var Companion_OptScope_ = CompanionStruct_OptScope_{}

type OptScope_NoBlock struct {
}

func (OptScope_NoBlock) isOptScope() {}

func (CompanionStruct_OptScope_) Create_NoBlock_() OptScope {
	return OptScope{OptScope_NoBlock{}}
}

func (_this OptScope) Is_NoBlock() bool {
	_, ok := _this.Get_().(OptScope_NoBlock)
	return ok
}

type OptScope_Blocked struct {
	Scope BudgetScope
}

func (OptScope_Blocked) isOptScope() {}

func (CompanionStruct_OptScope_) Create_Blocked_(Scope BudgetScope) OptScope {
	return OptScope{OptScope_Blocked{Scope}}
}

func (_this OptScope) Is_Blocked() bool {
	_, ok := _this.Get_().(OptScope_Blocked)
	return ok
}

func (CompanionStruct_OptScope_) Default() OptScope {
	return Companion_OptScope_.Create_NoBlock_()
}

func (_this OptScope) Dtor_scope() BudgetScope {
	return _this.Get_().(OptScope_Blocked).Scope
}

func (_this OptScope) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptScope_NoBlock:
		{
			return "DispatchModel.OptScope.NoBlock"
		}
	case OptScope_Blocked:
		{
			return "DispatchModel.OptScope.Blocked" + "(" + _dafny.String(data.Scope) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptScope) Equals(other OptScope) bool {
	switch data1 := _this.Get_().(type) {
	case OptScope_NoBlock:
		{
			_, ok := other.Get_().(OptScope_NoBlock)
			return ok
		}
	case OptScope_Blocked:
		{
			data2, ok := other.Get_().(OptScope_Blocked)
			return ok && data1.Scope.Equals(data2.Scope)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptScope) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptScope)
	return ok && _this.Equals(typed)
}

func Type_OptScope_() _dafny.TypeDescriptor {
	return type_OptScope_{}
}

type type_OptScope_ struct {
}

func (_this type_OptScope_) Default() interface{} {
	return Companion_OptScope_.Default()
}

func (_this type_OptScope_) String() string {
	return "DispatchModel.OptScope"
}
func (_this OptScope) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptScope{}

// End of datatype OptScope

// Definition of datatype DispatchStatus
type DispatchStatus struct {
	Data_DispatchStatus_
}

func (_this DispatchStatus) Get_() Data_DispatchStatus_ {
	return _this.Data_DispatchStatus_
}

type Data_DispatchStatus_ interface {
	isDispatchStatus()
}

type CompanionStruct_DispatchStatus_ struct {
}

var Companion_DispatchStatus_ = CompanionStruct_DispatchStatus_{}

type DispatchStatus_Allowed struct {
}

func (DispatchStatus_Allowed) isDispatchStatus() {}

func (CompanionStruct_DispatchStatus_) Create_Allowed_() DispatchStatus {
	return DispatchStatus{DispatchStatus_Allowed{}}
}

func (_this DispatchStatus) Is_Allowed() bool {
	_, ok := _this.Get_().(DispatchStatus_Allowed)
	return ok
}

type DispatchStatus_Queued struct {
}

func (DispatchStatus_Queued) isDispatchStatus() {}

func (CompanionStruct_DispatchStatus_) Create_Queued_() DispatchStatus {
	return DispatchStatus{DispatchStatus_Queued{}}
}

func (_this DispatchStatus) Is_Queued() bool {
	_, ok := _this.Get_().(DispatchStatus_Queued)
	return ok
}

type DispatchStatus_BlockedPolicy struct {
}

func (DispatchStatus_BlockedPolicy) isDispatchStatus() {}

func (CompanionStruct_DispatchStatus_) Create_BlockedPolicy_() DispatchStatus {
	return DispatchStatus{DispatchStatus_BlockedPolicy{}}
}

func (_this DispatchStatus) Is_BlockedPolicy() bool {
	_, ok := _this.Get_().(DispatchStatus_BlockedPolicy)
	return ok
}

type DispatchStatus_BlockedBudget struct {
	Scope BudgetScope
}

func (DispatchStatus_BlockedBudget) isDispatchStatus() {}

func (CompanionStruct_DispatchStatus_) Create_BlockedBudget_(Scope BudgetScope) DispatchStatus {
	return DispatchStatus{DispatchStatus_BlockedBudget{Scope}}
}

func (_this DispatchStatus) Is_BlockedBudget() bool {
	_, ok := _this.Get_().(DispatchStatus_BlockedBudget)
	return ok
}

type DispatchStatus_BlockedGrant struct {
}

func (DispatchStatus_BlockedGrant) isDispatchStatus() {}

func (CompanionStruct_DispatchStatus_) Create_BlockedGrant_() DispatchStatus {
	return DispatchStatus{DispatchStatus_BlockedGrant{}}
}

func (_this DispatchStatus) Is_BlockedGrant() bool {
	_, ok := _this.Get_().(DispatchStatus_BlockedGrant)
	return ok
}

func (CompanionStruct_DispatchStatus_) Default() DispatchStatus {
	return Companion_DispatchStatus_.Create_Allowed_()
}

func (_this DispatchStatus) Dtor_scope() BudgetScope {
	return _this.Get_().(DispatchStatus_BlockedBudget).Scope
}

func (_this DispatchStatus) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case DispatchStatus_Allowed:
		{
			return "DispatchModel.DispatchStatus.Allowed"
		}
	case DispatchStatus_Queued:
		{
			return "DispatchModel.DispatchStatus.Queued"
		}
	case DispatchStatus_BlockedPolicy:
		{
			return "DispatchModel.DispatchStatus.BlockedPolicy"
		}
	case DispatchStatus_BlockedBudget:
		{
			return "DispatchModel.DispatchStatus.BlockedBudget" + "(" + _dafny.String(data.Scope) + ")"
		}
	case DispatchStatus_BlockedGrant:
		{
			return "DispatchModel.DispatchStatus.BlockedGrant"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this DispatchStatus) Equals(other DispatchStatus) bool {
	switch data1 := _this.Get_().(type) {
	case DispatchStatus_Allowed:
		{
			_, ok := other.Get_().(DispatchStatus_Allowed)
			return ok
		}
	case DispatchStatus_Queued:
		{
			_, ok := other.Get_().(DispatchStatus_Queued)
			return ok
		}
	case DispatchStatus_BlockedPolicy:
		{
			_, ok := other.Get_().(DispatchStatus_BlockedPolicy)
			return ok
		}
	case DispatchStatus_BlockedBudget:
		{
			data2, ok := other.Get_().(DispatchStatus_BlockedBudget)
			return ok && data1.Scope.Equals(data2.Scope)
		}
	case DispatchStatus_BlockedGrant:
		{
			_, ok := other.Get_().(DispatchStatus_BlockedGrant)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this DispatchStatus) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(DispatchStatus)
	return ok && _this.Equals(typed)
}

func Type_DispatchStatus_() _dafny.TypeDescriptor {
	return type_DispatchStatus_{}
}

type type_DispatchStatus_ struct {
}

func (_this type_DispatchStatus_) Default() interface{} {
	return Companion_DispatchStatus_.Default()
}

func (_this type_DispatchStatus_) String() string {
	return "DispatchModel.DispatchStatus"
}
func (_this DispatchStatus) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = DispatchStatus{}

// End of datatype DispatchStatus

// Definition of datatype Amount
type Amount struct {
	Data_Amount_
}

func (_this Amount) Get_() Data_Amount_ {
	return _this.Data_Amount_
}

type Data_Amount_ interface {
	isAmount()
}

type CompanionStruct_Amount_ struct {
}

var Companion_Amount_ = CompanionStruct_Amount_{}

type Amount_Valid struct {
	Value _dafny.Int
}

func (Amount_Valid) isAmount() {}

func (CompanionStruct_Amount_) Create_Valid_(Value _dafny.Int) Amount {
	return Amount{Amount_Valid{Value}}
}

func (_this Amount) Is_Valid() bool {
	_, ok := _this.Get_().(Amount_Valid)
	return ok
}

type Amount_Invalid struct {
}

func (Amount_Invalid) isAmount() {}

func (CompanionStruct_Amount_) Create_Invalid_() Amount {
	return Amount{Amount_Invalid{}}
}

func (_this Amount) Is_Invalid() bool {
	_, ok := _this.Get_().(Amount_Invalid)
	return ok
}

func (CompanionStruct_Amount_) Default() Amount {
	return Companion_Amount_.Create_Valid_(_dafny.Zero)
}

func (_this Amount) Dtor_value() _dafny.Int {
	return _this.Get_().(Amount_Valid).Value
}

func (_this Amount) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Amount_Valid:
		{
			return "DispatchModel.Amount.Valid" + "(" + _dafny.String(data.Value) + ")"
		}
	case Amount_Invalid:
		{
			return "DispatchModel.Amount.Invalid"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Amount) Equals(other Amount) bool {
	switch data1 := _this.Get_().(type) {
	case Amount_Valid:
		{
			data2, ok := other.Get_().(Amount_Valid)
			return ok && data1.Value.Cmp(data2.Value) == 0
		}
	case Amount_Invalid:
		{
			_, ok := other.Get_().(Amount_Invalid)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Amount) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Amount)
	return ok && _this.Equals(typed)
}

func Type_Amount_() _dafny.TypeDescriptor {
	return type_Amount_{}
}

type type_Amount_ struct {
}

func (_this type_Amount_) Default() interface{} {
	return Companion_Amount_.Default()
}

func (_this type_Amount_) String() string {
	return "DispatchModel.Amount"
}
func (_this Amount) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Amount{}

// End of datatype Amount

// Definition of datatype OptionalCap
type OptionalCap struct {
	Data_OptionalCap_
}

func (_this OptionalCap) Get_() Data_OptionalCap_ {
	return _this.Data_OptionalCap_
}

type Data_OptionalCap_ interface {
	isOptionalCap()
}

type CompanionStruct_OptionalCap_ struct {
}

var Companion_OptionalCap_ = CompanionStruct_OptionalCap_{}

type OptionalCap_NoCap struct {
}

func (OptionalCap_NoCap) isOptionalCap() {}

func (CompanionStruct_OptionalCap_) Create_NoCap_() OptionalCap {
	return OptionalCap{OptionalCap_NoCap{}}
}

func (_this OptionalCap) Is_NoCap() bool {
	_, ok := _this.Get_().(OptionalCap_NoCap)
	return ok
}

type OptionalCap_Cap struct {
	Value _dafny.Int
}

func (OptionalCap_Cap) isOptionalCap() {}

func (CompanionStruct_OptionalCap_) Create_Cap_(Value _dafny.Int) OptionalCap {
	return OptionalCap{OptionalCap_Cap{Value}}
}

func (_this OptionalCap) Is_Cap() bool {
	_, ok := _this.Get_().(OptionalCap_Cap)
	return ok
}

func (CompanionStruct_OptionalCap_) Default() OptionalCap {
	return Companion_OptionalCap_.Create_NoCap_()
}

func (_this OptionalCap) Dtor_value() _dafny.Int {
	return _this.Get_().(OptionalCap_Cap).Value
}

func (_this OptionalCap) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptionalCap_NoCap:
		{
			return "DispatchModel.OptionalCap.NoCap"
		}
	case OptionalCap_Cap:
		{
			return "DispatchModel.OptionalCap.Cap" + "(" + _dafny.String(data.Value) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptionalCap) Equals(other OptionalCap) bool {
	switch data1 := _this.Get_().(type) {
	case OptionalCap_NoCap:
		{
			_, ok := other.Get_().(OptionalCap_NoCap)
			return ok
		}
	case OptionalCap_Cap:
		{
			data2, ok := other.Get_().(OptionalCap_Cap)
			return ok && data1.Value.Cmp(data2.Value) == 0
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptionalCap) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptionalCap)
	return ok && _this.Equals(typed)
}

func Type_OptionalCap_() _dafny.TypeDescriptor {
	return type_OptionalCap_{}
}

type type_OptionalCap_ struct {
}

func (_this type_OptionalCap_) Default() interface{} {
	return Companion_OptionalCap_.Default()
}

func (_this type_OptionalCap_) String() string {
	return "DispatchModel.OptionalCap"
}
func (_this OptionalCap) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptionalCap{}

// End of datatype OptionalCap

// Definition of datatype Budget
type Budget struct {
	Data_Budget_
}

func (_this Budget) Get_() Data_Budget_ {
	return _this.Data_Budget_
}

type Data_Budget_ interface {
	isBudget()
}

type CompanionStruct_Budget_ struct {
}

var Companion_Budget_ = CompanionStruct_Budget_{}

type Budget_Budget struct {
	RunSpend     Amount
	RunCap       OptionalCap
	RepoSpend    Amount
	RepoCap      OptionalCap
	DailySpend   Amount
	DailyCap     OptionalCap
	Estimate     Amount
	RunningSlots _dafny.Int
	MaxSlots     _dafny.Int
}

func (Budget_Budget) isBudget() {}

func (CompanionStruct_Budget_) Create_Budget_(RunSpend Amount, RunCap OptionalCap, RepoSpend Amount, RepoCap OptionalCap, DailySpend Amount, DailyCap OptionalCap, Estimate Amount, RunningSlots _dafny.Int, MaxSlots _dafny.Int) Budget {
	return Budget{Budget_Budget{RunSpend, RunCap, RepoSpend, RepoCap, DailySpend, DailyCap, Estimate, RunningSlots, MaxSlots}}
}

func (_this Budget) Is_Budget() bool {
	_, ok := _this.Get_().(Budget_Budget)
	return ok
}

func (CompanionStruct_Budget_) Default() Budget {
	return Companion_Budget_.Create_Budget_(Companion_Amount_.Default(), Companion_OptionalCap_.Default(), Companion_Amount_.Default(), Companion_OptionalCap_.Default(), Companion_Amount_.Default(), Companion_OptionalCap_.Default(), Companion_Amount_.Default(), _dafny.Zero, _dafny.Zero)
}

func (_this Budget) Dtor_runSpend() Amount {
	return _this.Get_().(Budget_Budget).RunSpend
}

func (_this Budget) Dtor_runCap() OptionalCap {
	return _this.Get_().(Budget_Budget).RunCap
}

func (_this Budget) Dtor_repoSpend() Amount {
	return _this.Get_().(Budget_Budget).RepoSpend
}

func (_this Budget) Dtor_repoCap() OptionalCap {
	return _this.Get_().(Budget_Budget).RepoCap
}

func (_this Budget) Dtor_dailySpend() Amount {
	return _this.Get_().(Budget_Budget).DailySpend
}

func (_this Budget) Dtor_dailyCap() OptionalCap {
	return _this.Get_().(Budget_Budget).DailyCap
}

func (_this Budget) Dtor_estimate() Amount {
	return _this.Get_().(Budget_Budget).Estimate
}

func (_this Budget) Dtor_runningSlots() _dafny.Int {
	return _this.Get_().(Budget_Budget).RunningSlots
}

func (_this Budget) Dtor_maxSlots() _dafny.Int {
	return _this.Get_().(Budget_Budget).MaxSlots
}

func (_this Budget) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Budget_Budget:
		{
			return "DispatchModel.Budget.Budget" + "(" + _dafny.String(data.RunSpend) + ", " + _dafny.String(data.RunCap) + ", " + _dafny.String(data.RepoSpend) + ", " + _dafny.String(data.RepoCap) + ", " + _dafny.String(data.DailySpend) + ", " + _dafny.String(data.DailyCap) + ", " + _dafny.String(data.Estimate) + ", " + _dafny.String(data.RunningSlots) + ", " + _dafny.String(data.MaxSlots) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Budget) Equals(other Budget) bool {
	switch data1 := _this.Get_().(type) {
	case Budget_Budget:
		{
			data2, ok := other.Get_().(Budget_Budget)
			return ok && data1.RunSpend.Equals(data2.RunSpend) && data1.RunCap.Equals(data2.RunCap) && data1.RepoSpend.Equals(data2.RepoSpend) && data1.RepoCap.Equals(data2.RepoCap) && data1.DailySpend.Equals(data2.DailySpend) && data1.DailyCap.Equals(data2.DailyCap) && data1.Estimate.Equals(data2.Estimate) && data1.RunningSlots.Cmp(data2.RunningSlots) == 0 && data1.MaxSlots.Cmp(data2.MaxSlots) == 0
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Budget) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Budget)
	return ok && _this.Equals(typed)
}

func Type_Budget_() _dafny.TypeDescriptor {
	return type_Budget_{}
}

type type_Budget_ struct {
}

func (_this type_Budget_) Default() interface{} {
	return Companion_Budget_.Default()
}

func (_this type_Budget_) String() string {
	return "DispatchModel.Budget"
}
func (_this Budget) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Budget{}

// End of datatype Budget

// Definition of datatype DecisionRef
type DecisionRef struct {
	Data_DecisionRef_
}

func (_this DecisionRef) Get_() Data_DecisionRef_ {
	return _this.Data_DecisionRef_
}

type Data_DecisionRef_ interface {
	isDecisionRef()
}

type CompanionStruct_DecisionRef_ struct {
}

var Companion_DecisionRef_ = CompanionStruct_DecisionRef_{}

type DecisionRef_NoDecision struct {
}

func (DecisionRef_NoDecision) isDecisionRef() {}

func (CompanionStruct_DecisionRef_) Create_NoDecision_() DecisionRef {
	return DecisionRef{DecisionRef_NoDecision{}}
}

func (_this DecisionRef) Is_NoDecision() bool {
	_, ok := _this.Get_().(DecisionRef_NoDecision)
	return ok
}

type DecisionRef_Decision struct {
	RunId          _dafny.Sequence
	RepoId         _dafny.Sequence
	IntegrationSet bool
}

func (DecisionRef_Decision) isDecisionRef() {}

func (CompanionStruct_DecisionRef_) Create_Decision_(RunId _dafny.Sequence, RepoId _dafny.Sequence, IntegrationSet bool) DecisionRef {
	return DecisionRef{DecisionRef_Decision{RunId, RepoId, IntegrationSet}}
}

func (_this DecisionRef) Is_Decision() bool {
	_, ok := _this.Get_().(DecisionRef_Decision)
	return ok
}

func (CompanionStruct_DecisionRef_) Default() DecisionRef {
	return Companion_DecisionRef_.Create_NoDecision_()
}

func (_this DecisionRef) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(DecisionRef_Decision).RunId
}

func (_this DecisionRef) Dtor_repoId() _dafny.Sequence {
	return _this.Get_().(DecisionRef_Decision).RepoId
}

func (_this DecisionRef) Dtor_integrationSet() bool {
	return _this.Get_().(DecisionRef_Decision).IntegrationSet
}

func (_this DecisionRef) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case DecisionRef_NoDecision:
		{
			return "DispatchModel.DecisionRef.NoDecision"
		}
	case DecisionRef_Decision:
		{
			return "DispatchModel.DecisionRef.Decision" + "(" + data.RunId.VerbatimString(true) + ", " + data.RepoId.VerbatimString(true) + ", " + _dafny.String(data.IntegrationSet) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this DecisionRef) Equals(other DecisionRef) bool {
	switch data1 := _this.Get_().(type) {
	case DecisionRef_NoDecision:
		{
			_, ok := other.Get_().(DecisionRef_NoDecision)
			return ok
		}
	case DecisionRef_Decision:
		{
			data2, ok := other.Get_().(DecisionRef_Decision)
			return ok && data1.RunId.Equals(data2.RunId) && data1.RepoId.Equals(data2.RepoId) && data1.IntegrationSet == data2.IntegrationSet
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this DecisionRef) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(DecisionRef)
	return ok && _this.Equals(typed)
}

func Type_DecisionRef_() _dafny.TypeDescriptor {
	return type_DecisionRef_{}
}

type type_DecisionRef_ struct {
}

func (_this type_DecisionRef_) Default() interface{} {
	return Companion_DecisionRef_.Default()
}

func (_this type_DecisionRef_) String() string {
	return "DispatchModel.DecisionRef"
}
func (_this DecisionRef) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = DecisionRef{}

// End of datatype DecisionRef

// Definition of datatype GrantRef
type GrantRef struct {
	Data_GrantRef_
}

func (_this GrantRef) Get_() Data_GrantRef_ {
	return _this.Data_GrantRef_
}

type Data_GrantRef_ interface {
	isGrantRef()
}

type CompanionStruct_GrantRef_ struct {
}

var Companion_GrantRef_ = CompanionStruct_GrantRef_{}

type GrantRef_NoGrant struct {
}

func (GrantRef_NoGrant) isGrantRef() {}

func (CompanionStruct_GrantRef_) Create_NoGrant_() GrantRef {
	return GrantRef{GrantRef_NoGrant{}}
}

func (_this GrantRef) Is_NoGrant() bool {
	_, ok := _this.Get_().(GrantRef_NoGrant)
	return ok
}

type GrantRef_Grant struct {
	RunId      _dafny.Sequence
	ResourceId _dafny.Sequence
}

func (GrantRef_Grant) isGrantRef() {}

func (CompanionStruct_GrantRef_) Create_Grant_(RunId _dafny.Sequence, ResourceId _dafny.Sequence) GrantRef {
	return GrantRef{GrantRef_Grant{RunId, ResourceId}}
}

func (_this GrantRef) Is_Grant() bool {
	_, ok := _this.Get_().(GrantRef_Grant)
	return ok
}

func (CompanionStruct_GrantRef_) Default() GrantRef {
	return Companion_GrantRef_.Create_NoGrant_()
}

func (_this GrantRef) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(GrantRef_Grant).RunId
}

func (_this GrantRef) Dtor_resourceId() _dafny.Sequence {
	return _this.Get_().(GrantRef_Grant).ResourceId
}

func (_this GrantRef) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case GrantRef_NoGrant:
		{
			return "DispatchModel.GrantRef.NoGrant"
		}
	case GrantRef_Grant:
		{
			return "DispatchModel.GrantRef.Grant" + "(" + data.RunId.VerbatimString(true) + ", " + data.ResourceId.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this GrantRef) Equals(other GrantRef) bool {
	switch data1 := _this.Get_().(type) {
	case GrantRef_NoGrant:
		{
			_, ok := other.Get_().(GrantRef_NoGrant)
			return ok
		}
	case GrantRef_Grant:
		{
			data2, ok := other.Get_().(GrantRef_Grant)
			return ok && data1.RunId.Equals(data2.RunId) && data1.ResourceId.Equals(data2.ResourceId)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this GrantRef) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(GrantRef)
	return ok && _this.Equals(typed)
}

func Type_GrantRef_() _dafny.TypeDescriptor {
	return type_GrantRef_{}
}

type type_GrantRef_ struct {
}

func (_this type_GrantRef_) Default() interface{} {
	return Companion_GrantRef_.Default()
}

func (_this type_GrantRef_) String() string {
	return "DispatchModel.GrantRef"
}
func (_this GrantRef) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = GrantRef{}

// End of datatype GrantRef

// Definition of datatype Run
type Run struct {
	Data_Run_
}

func (_this Run) Get_() Data_Run_ {
	return _this.Data_Run_
}

type Data_Run_ interface {
	isRun()
}

type CompanionStruct_Run_ struct {
}

var Companion_Run_ = CompanionStruct_Run_{}

type Run_Run struct {
	RunId         _dafny.Sequence
	RepoId        _dafny.Sequence
	Deliverable   Deliverable
	ParentSet     bool
	HasChildClass bool
}

func (Run_Run) isRun() {}

func (CompanionStruct_Run_) Create_Run_(RunId _dafny.Sequence, RepoId _dafny.Sequence, Deliverable Deliverable, ParentSet bool, HasChildClass bool) Run {
	return Run{Run_Run{RunId, RepoId, Deliverable, ParentSet, HasChildClass}}
}

func (_this Run) Is_Run() bool {
	_, ok := _this.Get_().(Run_Run)
	return ok
}

func (CompanionStruct_Run_) Default() Run {
	return Companion_Run_.Create_Run_(_dafny.EmptySeq, _dafny.EmptySeq, Companion_Deliverable_.Default(), false, false)
}

func (_this Run) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(Run_Run).RunId
}

func (_this Run) Dtor_repoId() _dafny.Sequence {
	return _this.Get_().(Run_Run).RepoId
}

func (_this Run) Dtor_deliverable() Deliverable {
	return _this.Get_().(Run_Run).Deliverable
}

func (_this Run) Dtor_parentSet() bool {
	return _this.Get_().(Run_Run).ParentSet
}

func (_this Run) Dtor_hasChildClass() bool {
	return _this.Get_().(Run_Run).HasChildClass
}

func (_this Run) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Run_Run:
		{
			return "DispatchModel.Run.Run" + "(" + data.RunId.VerbatimString(true) + ", " + data.RepoId.VerbatimString(true) + ", " + _dafny.String(data.Deliverable) + ", " + _dafny.String(data.ParentSet) + ", " + _dafny.String(data.HasChildClass) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Run) Equals(other Run) bool {
	switch data1 := _this.Get_().(type) {
	case Run_Run:
		{
			data2, ok := other.Get_().(Run_Run)
			return ok && data1.RunId.Equals(data2.RunId) && data1.RepoId.Equals(data2.RepoId) && data1.Deliverable.Equals(data2.Deliverable) && data1.ParentSet == data2.ParentSet && data1.HasChildClass == data2.HasChildClass
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Run) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Run)
	return ok && _this.Equals(typed)
}

func Type_Run_() _dafny.TypeDescriptor {
	return type_Run_{}
}

type type_Run_ struct {
}

func (_this type_Run_) Default() interface{} {
	return Companion_Run_.Default()
}

func (_this type_Run_) String() string {
	return "DispatchModel.Run"
}
func (_this Run) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Run{}

// End of datatype Run

// Definition of datatype Request
type Request struct {
	Data_Request_
}

func (_this Request) Get_() Data_Request_ {
	return _this.Data_Request_
}

type Data_Request_ interface {
	isRequest()
}

type CompanionStruct_Request_ struct {
}

var Companion_Request_ = CompanionStruct_Request_{}

type Request_Request struct {
	Run      Run
	Purpose  Purpose
	Policy   PolicyEval
	Decision DecisionRef
	Grant    GrantRef
	Budget   Budget
}

func (Request_Request) isRequest() {}

func (CompanionStruct_Request_) Create_Request_(Run Run, Purpose Purpose, Policy PolicyEval, Decision DecisionRef, Grant GrantRef, Budget Budget) Request {
	return Request{Request_Request{Run, Purpose, Policy, Decision, Grant, Budget}}
}

func (_this Request) Is_Request() bool {
	_, ok := _this.Get_().(Request_Request)
	return ok
}

func (CompanionStruct_Request_) Default() Request {
	return Companion_Request_.Create_Request_(Companion_Run_.Default(), Companion_Purpose_.Default(), Companion_PolicyEval_.Default(), Companion_DecisionRef_.Default(), Companion_GrantRef_.Default(), Companion_Budget_.Default())
}

func (_this Request) Dtor_run() Run {
	return _this.Get_().(Request_Request).Run
}

func (_this Request) Dtor_purpose() Purpose {
	return _this.Get_().(Request_Request).Purpose
}

func (_this Request) Dtor_policy() PolicyEval {
	return _this.Get_().(Request_Request).Policy
}

func (_this Request) Dtor_decision() DecisionRef {
	return _this.Get_().(Request_Request).Decision
}

func (_this Request) Dtor_grant() GrantRef {
	return _this.Get_().(Request_Request).Grant
}

func (_this Request) Dtor_budget() Budget {
	return _this.Get_().(Request_Request).Budget
}

func (_this Request) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Request_Request:
		{
			return "DispatchModel.Request.Request" + "(" + _dafny.String(data.Run) + ", " + _dafny.String(data.Purpose) + ", " + _dafny.String(data.Policy) + ", " + _dafny.String(data.Decision) + ", " + _dafny.String(data.Grant) + ", " + _dafny.String(data.Budget) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Request) Equals(other Request) bool {
	switch data1 := _this.Get_().(type) {
	case Request_Request:
		{
			data2, ok := other.Get_().(Request_Request)
			return ok && data1.Run.Equals(data2.Run) && data1.Purpose.Equals(data2.Purpose) && data1.Policy.Equals(data2.Policy) && data1.Decision.Equals(data2.Decision) && data1.Grant.Equals(data2.Grant) && data1.Budget.Equals(data2.Budget)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Request) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Request)
	return ok && _this.Equals(typed)
}

func Type_Request_() _dafny.TypeDescriptor {
	return type_Request_{}
}

type type_Request_ struct {
}

func (_this type_Request_) Default() interface{} {
	return Companion_Request_.Default()
}

func (_this type_Request_) String() string {
	return "DispatchModel.Request"
}
func (_this Request) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Request{}

// End of datatype Request
