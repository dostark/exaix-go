// Package ConfinementModel
// Dafny module ConfinementModel compiled into Go

package ConfinementModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype Segment
type Segment struct {
	Data_Segment_
}

func (_this Segment) Get_() Data_Segment_ {
	return _this.Data_Segment_
}

type Data_Segment_ interface {
	isSegment()
}

type CompanionStruct_Segment_ struct {
}

var Companion_Segment_ = CompanionStruct_Segment_{}

type Segment_Name struct {
	Text _dafny.Sequence
}

func (Segment_Name) isSegment() {}

func (CompanionStruct_Segment_) Create_Name_(Text _dafny.Sequence) Segment {
	return Segment{Segment_Name{Text}}
}

func (_this Segment) Is_Name() bool {
	_, ok := _this.Get_().(Segment_Name)
	return ok
}

type Segment_Empty struct {
}

func (Segment_Empty) isSegment() {}

func (CompanionStruct_Segment_) Create_Empty_() Segment {
	return Segment{Segment_Empty{}}
}

func (_this Segment) Is_Empty() bool {
	_, ok := _this.Get_().(Segment_Empty)
	return ok
}

type Segment_Dot struct {
}

func (Segment_Dot) isSegment() {}

func (CompanionStruct_Segment_) Create_Dot_() Segment {
	return Segment{Segment_Dot{}}
}

func (_this Segment) Is_Dot() bool {
	_, ok := _this.Get_().(Segment_Dot)
	return ok
}

type Segment_DotDot struct {
}

func (Segment_DotDot) isSegment() {}

func (CompanionStruct_Segment_) Create_DotDot_() Segment {
	return Segment{Segment_DotDot{}}
}

func (_this Segment) Is_DotDot() bool {
	_, ok := _this.Get_().(Segment_DotDot)
	return ok
}

func (CompanionStruct_Segment_) Default() Segment {
	return Companion_Segment_.Create_Name_(_dafny.EmptySeq)
}

func (_this Segment) Dtor_text() _dafny.Sequence {
	return _this.Get_().(Segment_Name).Text
}

func (_this Segment) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Segment_Name:
		{
			return "ConfinementModel.Segment.Name" + "(" + data.Text.VerbatimString(true) + ")"
		}
	case Segment_Empty:
		{
			return "ConfinementModel.Segment.Empty"
		}
	case Segment_Dot:
		{
			return "ConfinementModel.Segment.Dot"
		}
	case Segment_DotDot:
		{
			return "ConfinementModel.Segment.DotDot"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Segment) Equals(other Segment) bool {
	switch data1 := _this.Get_().(type) {
	case Segment_Name:
		{
			data2, ok := other.Get_().(Segment_Name)
			return ok && data1.Text.Equals(data2.Text)
		}
	case Segment_Empty:
		{
			_, ok := other.Get_().(Segment_Empty)
			return ok
		}
	case Segment_Dot:
		{
			_, ok := other.Get_().(Segment_Dot)
			return ok
		}
	case Segment_DotDot:
		{
			_, ok := other.Get_().(Segment_DotDot)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Segment) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Segment)
	return ok && _this.Equals(typed)
}

func Type_Segment_() _dafny.TypeDescriptor {
	return type_Segment_{}
}

type type_Segment_ struct {
}

func (_this type_Segment_) Default() interface{} {
	return Companion_Segment_.Default()
}

func (_this type_Segment_) String() string {
	return "ConfinementModel.Segment"
}
func (_this Segment) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Segment{}

// End of datatype Segment

// Definition of datatype OptAlias
type OptAlias struct {
	Data_OptAlias_
}

func (_this OptAlias) Get_() Data_OptAlias_ {
	return _this.Data_OptAlias_
}

type Data_OptAlias_ interface {
	isOptAlias()
}

type CompanionStruct_OptAlias_ struct {
}

var Companion_OptAlias_ = CompanionStruct_OptAlias_{}

type OptAlias_NoAlias struct {
}

func (OptAlias_NoAlias) isOptAlias() {}

func (CompanionStruct_OptAlias_) Create_NoAlias_() OptAlias {
	return OptAlias{OptAlias_NoAlias{}}
}

func (_this OptAlias) Is_NoAlias() bool {
	_, ok := _this.Get_().(OptAlias_NoAlias)
	return ok
}

type OptAlias_SomeAlias struct {
	Value _dafny.Sequence
}

func (OptAlias_SomeAlias) isOptAlias() {}

func (CompanionStruct_OptAlias_) Create_SomeAlias_(Value _dafny.Sequence) OptAlias {
	return OptAlias{OptAlias_SomeAlias{Value}}
}

func (_this OptAlias) Is_SomeAlias() bool {
	_, ok := _this.Get_().(OptAlias_SomeAlias)
	return ok
}

func (CompanionStruct_OptAlias_) Default() OptAlias {
	return Companion_OptAlias_.Create_NoAlias_()
}

func (_this OptAlias) Dtor_value() _dafny.Sequence {
	return _this.Get_().(OptAlias_SomeAlias).Value
}

func (_this OptAlias) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptAlias_NoAlias:
		{
			return "ConfinementModel.OptAlias.NoAlias"
		}
	case OptAlias_SomeAlias:
		{
			return "ConfinementModel.OptAlias.SomeAlias" + "(" + data.Value.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptAlias) Equals(other OptAlias) bool {
	switch data1 := _this.Get_().(type) {
	case OptAlias_NoAlias:
		{
			_, ok := other.Get_().(OptAlias_NoAlias)
			return ok
		}
	case OptAlias_SomeAlias:
		{
			data2, ok := other.Get_().(OptAlias_SomeAlias)
			return ok && data1.Value.Equals(data2.Value)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptAlias) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptAlias)
	return ok && _this.Equals(typed)
}

func Type_OptAlias_() _dafny.TypeDescriptor {
	return type_OptAlias_{}
}

type type_OptAlias_ struct {
}

func (_this type_OptAlias_) Default() interface{} {
	return Companion_OptAlias_.Default()
}

func (_this type_OptAlias_) String() string {
	return "ConfinementModel.OptAlias"
}
func (_this OptAlias) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptAlias{}

// End of datatype OptAlias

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
	Absolute  bool
	PathAlias OptAlias
	Segments  _dafny.Sequence
}

func (Input_Input) isInput() {}

func (CompanionStruct_Input_) Create_Input_(Absolute bool, PathAlias OptAlias, Segments _dafny.Sequence) Input {
	return Input{Input_Input{Absolute, PathAlias, Segments}}
}

func (_this Input) Is_Input() bool {
	_, ok := _this.Get_().(Input_Input)
	return ok
}

func (CompanionStruct_Input_) Default() Input {
	return Companion_Input_.Create_Input_(false, Companion_OptAlias_.Default(), _dafny.EmptySeq)
}

func (_this Input) Dtor_absolute() bool {
	return _this.Get_().(Input_Input).Absolute
}

func (_this Input) Dtor_pathAlias() OptAlias {
	return _this.Get_().(Input_Input).PathAlias
}

func (_this Input) Dtor_segments() _dafny.Sequence {
	return _this.Get_().(Input_Input).Segments
}

func (_this Input) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Input_Input:
		{
			return "ConfinementModel.Input.Input" + "(" + _dafny.String(data.Absolute) + ", " + _dafny.String(data.PathAlias) + ", " + _dafny.String(data.Segments) + ")"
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
			return ok && data1.Absolute == data2.Absolute && data1.PathAlias.Equals(data2.PathAlias) && data1.Segments.Equals(data2.Segments)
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
	return "ConfinementModel.Input"
}
func (_this Input) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Input{}

// End of datatype Input

// Definition of datatype NormResult
type NormResult struct {
	Data_NormResult_
}

func (_this NormResult) Get_() Data_NormResult_ {
	return _this.Data_NormResult_
}

type Data_NormResult_ interface {
	isNormResult()
}

type CompanionStruct_NormResult_ struct {
}

var Companion_NormResult_ = CompanionStruct_NormResult_{}

type NormResult_NormOk struct {
	Path _dafny.Sequence
}

func (NormResult_NormOk) isNormResult() {}

func (CompanionStruct_NormResult_) Create_NormOk_(Path _dafny.Sequence) NormResult {
	return NormResult{NormResult_NormOk{Path}}
}

func (_this NormResult) Is_NormOk() bool {
	_, ok := _this.Get_().(NormResult_NormOk)
	return ok
}

type NormResult_NormDenied struct {
}

func (NormResult_NormDenied) isNormResult() {}

func (CompanionStruct_NormResult_) Create_NormDenied_() NormResult {
	return NormResult{NormResult_NormDenied{}}
}

func (_this NormResult) Is_NormDenied() bool {
	_, ok := _this.Get_().(NormResult_NormDenied)
	return ok
}

func (CompanionStruct_NormResult_) Default() NormResult {
	return Companion_NormResult_.Create_NormOk_(_dafny.EmptySeq)
}

func (_this NormResult) Dtor_path() _dafny.Sequence {
	return _this.Get_().(NormResult_NormOk).Path
}

func (_this NormResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case NormResult_NormOk:
		{
			return "ConfinementModel.NormResult.NormOk" + "(" + _dafny.String(data.Path) + ")"
		}
	case NormResult_NormDenied:
		{
			return "ConfinementModel.NormResult.NormDenied"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this NormResult) Equals(other NormResult) bool {
	switch data1 := _this.Get_().(type) {
	case NormResult_NormOk:
		{
			data2, ok := other.Get_().(NormResult_NormOk)
			return ok && data1.Path.Equals(data2.Path)
		}
	case NormResult_NormDenied:
		{
			_, ok := other.Get_().(NormResult_NormDenied)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this NormResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(NormResult)
	return ok && _this.Equals(typed)
}

func Type_NormResult_() _dafny.TypeDescriptor {
	return type_NormResult_{}
}

type type_NormResult_ struct {
}

func (_this type_NormResult_) Default() interface{} {
	return Companion_NormResult_.Default()
}

func (_this type_NormResult_) String() string {
	return "ConfinementModel.NormResult"
}
func (_this NormResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = NormResult{}

// End of datatype NormResult

// Definition of datatype ConfineResult
type ConfineResult struct {
	Data_ConfineResult_
}

func (_this ConfineResult) Get_() Data_ConfineResult_ {
	return _this.Data_ConfineResult_
}

type Data_ConfineResult_ interface {
	isConfineResult()
}

type CompanionStruct_ConfineResult_ struct {
}

var Companion_ConfineResult_ = CompanionStruct_ConfineResult_{}

type ConfineResult_Denied struct {
}

func (ConfineResult_Denied) isConfineResult() {}

func (CompanionStruct_ConfineResult_) Create_Denied_() ConfineResult {
	return ConfineResult{ConfineResult_Denied{}}
}

func (_this ConfineResult) Is_Denied() bool {
	_, ok := _this.Get_().(ConfineResult_Denied)
	return ok
}

type ConfineResult_Relative struct {
	Path _dafny.Sequence
}

func (ConfineResult_Relative) isConfineResult() {}

func (CompanionStruct_ConfineResult_) Create_Relative_(Path _dafny.Sequence) ConfineResult {
	return ConfineResult{ConfineResult_Relative{Path}}
}

func (_this ConfineResult) Is_Relative() bool {
	_, ok := _this.Get_().(ConfineResult_Relative)
	return ok
}

func (CompanionStruct_ConfineResult_) Default() ConfineResult {
	return Companion_ConfineResult_.Create_Denied_()
}

func (_this ConfineResult) Dtor_path() _dafny.Sequence {
	return _this.Get_().(ConfineResult_Relative).Path
}

func (_this ConfineResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ConfineResult_Denied:
		{
			return "ConfinementModel.ConfineResult.Denied"
		}
	case ConfineResult_Relative:
		{
			return "ConfinementModel.ConfineResult.Relative" + "(" + _dafny.String(data.Path) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ConfineResult) Equals(other ConfineResult) bool {
	switch data1 := _this.Get_().(type) {
	case ConfineResult_Denied:
		{
			_, ok := other.Get_().(ConfineResult_Denied)
			return ok
		}
	case ConfineResult_Relative:
		{
			data2, ok := other.Get_().(ConfineResult_Relative)
			return ok && data1.Path.Equals(data2.Path)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ConfineResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ConfineResult)
	return ok && _this.Equals(typed)
}

func Type_ConfineResult_() _dafny.TypeDescriptor {
	return type_ConfineResult_{}
}

type type_ConfineResult_ struct {
}

func (_this type_ConfineResult_) Default() interface{} {
	return Companion_ConfineResult_.Default()
}

func (_this type_ConfineResult_) String() string {
	return "ConfinementModel.ConfineResult"
}
func (_this ConfineResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ConfineResult{}

// End of datatype ConfineResult
