// Package ToolOfferModel
// Dafny module ToolOfferModel compiled into Go

package ToolOfferModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype Offer
type Offer struct {
	Data_Offer_
}

func (_this Offer) Get_() Data_Offer_ {
	return _this.Data_Offer_
}

type Data_Offer_ interface {
	isOffer()
}

type CompanionStruct_Offer_ struct {
}

var Companion_Offer_ = CompanionStruct_Offer_{}

type Offer_Offer struct {
	Offered  _dafny.Set
	Unported _dafny.Set
}

func (Offer_Offer) isOffer() {}

func (CompanionStruct_Offer_) Create_Offer_(Offered _dafny.Set, Unported _dafny.Set) Offer {
	return Offer{Offer_Offer{Offered, Unported}}
}

func (_this Offer) Is_Offer() bool {
	_, ok := _this.Get_().(Offer_Offer)
	return ok
}

func (CompanionStruct_Offer_) Default() Offer {
	return Companion_Offer_.Create_Offer_(_dafny.EmptySet, _dafny.EmptySet)
}

func (_this Offer) Dtor_offered() _dafny.Set {
	return _this.Get_().(Offer_Offer).Offered
}

func (_this Offer) Dtor_unported() _dafny.Set {
	return _this.Get_().(Offer_Offer).Unported
}

func (_this Offer) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Offer_Offer:
		{
			return "ToolOfferModel.Offer.Offer" + "(" + _dafny.String(data.Offered) + ", " + _dafny.String(data.Unported) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Offer) Equals(other Offer) bool {
	switch data1 := _this.Get_().(type) {
	case Offer_Offer:
		{
			data2, ok := other.Get_().(Offer_Offer)
			return ok && data1.Offered.Equals(data2.Offered) && data1.Unported.Equals(data2.Unported)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Offer) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Offer)
	return ok && _this.Equals(typed)
}

func Type_Offer_() _dafny.TypeDescriptor {
	return type_Offer_{}
}

type type_Offer_ struct {
}

func (_this type_Offer_) Default() interface{} {
	return Companion_Offer_.Default()
}

func (_this type_Offer_) String() string {
	return "ToolOfferModel.Offer"
}
func (_this Offer) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Offer{}

// End of datatype Offer

// Definition of datatype OptStringSet
type OptStringSet struct {
	Data_OptStringSet_
}

func (_this OptStringSet) Get_() Data_OptStringSet_ {
	return _this.Data_OptStringSet_
}

type Data_OptStringSet_ interface {
	isOptStringSet()
}

type CompanionStruct_OptStringSet_ struct {
}

var Companion_OptStringSet_ = CompanionStruct_OptStringSet_{}

type OptStringSet_NoSet struct {
}

func (OptStringSet_NoSet) isOptStringSet() {}

func (CompanionStruct_OptStringSet_) Create_NoSet_() OptStringSet {
	return OptStringSet{OptStringSet_NoSet{}}
}

func (_this OptStringSet) Is_NoSet() bool {
	_, ok := _this.Get_().(OptStringSet_NoSet)
	return ok
}

type OptStringSet_SomeSet struct {
	Values _dafny.Set
}

func (OptStringSet_SomeSet) isOptStringSet() {}

func (CompanionStruct_OptStringSet_) Create_SomeSet_(Values _dafny.Set) OptStringSet {
	return OptStringSet{OptStringSet_SomeSet{Values}}
}

func (_this OptStringSet) Is_SomeSet() bool {
	_, ok := _this.Get_().(OptStringSet_SomeSet)
	return ok
}

func (CompanionStruct_OptStringSet_) Default() OptStringSet {
	return Companion_OptStringSet_.Create_NoSet_()
}

func (_this OptStringSet) Dtor_values() _dafny.Set {
	return _this.Get_().(OptStringSet_SomeSet).Values
}

func (_this OptStringSet) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptStringSet_NoSet:
		{
			return "ToolOfferModel.OptStringSet.NoSet"
		}
	case OptStringSet_SomeSet:
		{
			return "ToolOfferModel.OptStringSet.SomeSet" + "(" + _dafny.String(data.Values) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptStringSet) Equals(other OptStringSet) bool {
	switch data1 := _this.Get_().(type) {
	case OptStringSet_NoSet:
		{
			_, ok := other.Get_().(OptStringSet_NoSet)
			return ok
		}
	case OptStringSet_SomeSet:
		{
			data2, ok := other.Get_().(OptStringSet_SomeSet)
			return ok && data1.Values.Equals(data2.Values)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptStringSet) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptStringSet)
	return ok && _this.Equals(typed)
}

func Type_OptStringSet_() _dafny.TypeDescriptor {
	return type_OptStringSet_{}
}

type type_OptStringSet_ struct {
}

func (_this type_OptStringSet_) Default() interface{} {
	return Companion_OptStringSet_.Default()
}

func (_this type_OptStringSet_) String() string {
	return "ToolOfferModel.OptStringSet"
}
func (_this OptStringSet) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptStringSet{}

// End of datatype OptStringSet

// Definition of datatype Portal
type Portal struct {
	Data_Portal_
}

func (_this Portal) Get_() Data_Portal_ {
	return _this.Data_Portal_
}

type Data_Portal_ interface {
	isPortal()
}

type CompanionStruct_Portal_ struct {
}

var Companion_Portal_ = CompanionStruct_Portal_{}

type Portal_Portal struct {
	Alias         _dafny.Sequence
	AgentsAllowed OptStringSet
	Operations    OptStringSet
}

func (Portal_Portal) isPortal() {}

func (CompanionStruct_Portal_) Create_Portal_(Alias _dafny.Sequence, AgentsAllowed OptStringSet, Operations OptStringSet) Portal {
	return Portal{Portal_Portal{Alias, AgentsAllowed, Operations}}
}

func (_this Portal) Is_Portal() bool {
	_, ok := _this.Get_().(Portal_Portal)
	return ok
}

func (CompanionStruct_Portal_) Default() Portal {
	return Companion_Portal_.Create_Portal_(_dafny.EmptySeq, Companion_OptStringSet_.Default(), Companion_OptStringSet_.Default())
}

func (_this Portal) Dtor_alias() _dafny.Sequence {
	return _this.Get_().(Portal_Portal).Alias
}

func (_this Portal) Dtor_agentsAllowed() OptStringSet {
	return _this.Get_().(Portal_Portal).AgentsAllowed
}

func (_this Portal) Dtor_operations() OptStringSet {
	return _this.Get_().(Portal_Portal).Operations
}

func (_this Portal) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Portal_Portal:
		{
			return "ToolOfferModel.Portal.Portal" + "(" + data.Alias.VerbatimString(true) + ", " + _dafny.String(data.AgentsAllowed) + ", " + _dafny.String(data.Operations) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Portal) Equals(other Portal) bool {
	switch data1 := _this.Get_().(type) {
	case Portal_Portal:
		{
			data2, ok := other.Get_().(Portal_Portal)
			return ok && data1.Alias.Equals(data2.Alias) && data1.AgentsAllowed.Equals(data2.AgentsAllowed) && data1.Operations.Equals(data2.Operations)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Portal) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Portal)
	return ok && _this.Equals(typed)
}

func Type_Portal_() _dafny.TypeDescriptor {
	return type_Portal_{}
}

type type_Portal_ struct {
}

func (_this type_Portal_) Default() interface{} {
	return Companion_Portal_.Default()
}

func (_this type_Portal_) String() string {
	return "ToolOfferModel.Portal"
}
func (_this Portal) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Portal{}

// End of datatype Portal

// Definition of datatype OptPortal
type OptPortal struct {
	Data_OptPortal_
}

func (_this OptPortal) Get_() Data_OptPortal_ {
	return _this.Data_OptPortal_
}

type Data_OptPortal_ interface {
	isOptPortal()
}

type CompanionStruct_OptPortal_ struct {
}

var Companion_OptPortal_ = CompanionStruct_OptPortal_{}

type OptPortal_NoPortal struct {
}

func (OptPortal_NoPortal) isOptPortal() {}

func (CompanionStruct_OptPortal_) Create_NoPortal_() OptPortal {
	return OptPortal{OptPortal_NoPortal{}}
}

func (_this OptPortal) Is_NoPortal() bool {
	_, ok := _this.Get_().(OptPortal_NoPortal)
	return ok
}

type OptPortal_SomePortal struct {
	Portal Portal
}

func (OptPortal_SomePortal) isOptPortal() {}

func (CompanionStruct_OptPortal_) Create_SomePortal_(Portal Portal) OptPortal {
	return OptPortal{OptPortal_SomePortal{Portal}}
}

func (_this OptPortal) Is_SomePortal() bool {
	_, ok := _this.Get_().(OptPortal_SomePortal)
	return ok
}

func (CompanionStruct_OptPortal_) Default() OptPortal {
	return Companion_OptPortal_.Create_NoPortal_()
}

func (_this OptPortal) Dtor_portal() Portal {
	return _this.Get_().(OptPortal_SomePortal).Portal
}

func (_this OptPortal) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptPortal_NoPortal:
		{
			return "ToolOfferModel.OptPortal.NoPortal"
		}
	case OptPortal_SomePortal:
		{
			return "ToolOfferModel.OptPortal.SomePortal" + "(" + _dafny.String(data.Portal) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptPortal) Equals(other OptPortal) bool {
	switch data1 := _this.Get_().(type) {
	case OptPortal_NoPortal:
		{
			_, ok := other.Get_().(OptPortal_NoPortal)
			return ok
		}
	case OptPortal_SomePortal:
		{
			data2, ok := other.Get_().(OptPortal_SomePortal)
			return ok && data1.Portal.Equals(data2.Portal)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptPortal) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptPortal)
	return ok && _this.Equals(typed)
}

func Type_OptPortal_() _dafny.TypeDescriptor {
	return type_OptPortal_{}
}

type type_OptPortal_ struct {
}

func (_this type_OptPortal_) Default() interface{} {
	return Companion_OptPortal_.Default()
}

func (_this type_OptPortal_) String() string {
	return "ToolOfferModel.OptPortal"
}
func (_this OptPortal) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptPortal{}

// End of datatype OptPortal
