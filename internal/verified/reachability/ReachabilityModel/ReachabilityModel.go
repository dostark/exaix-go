// Package ReachabilityModel
// Dafny module ReachabilityModel compiled into Go

package ReachabilityModel

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__

type Dummy__ struct{}

// Definition of datatype OptDigest
type OptDigest struct {
	Data_OptDigest_
}

func (_this OptDigest) Get_() Data_OptDigest_ {
	return _this.Data_OptDigest_
}

type Data_OptDigest_ interface {
	isOptDigest()
}

type CompanionStruct_OptDigest_ struct {
}

var Companion_OptDigest_ = CompanionStruct_OptDigest_{}

type OptDigest_Absent struct {
}

func (OptDigest_Absent) isOptDigest() {}

func (CompanionStruct_OptDigest_) Create_Absent_() OptDigest {
	return OptDigest{OptDigest_Absent{}}
}

func (_this OptDigest) Is_Absent() bool {
	_, ok := _this.Get_().(OptDigest_Absent)
	return ok
}

type OptDigest_Present struct {
	Digest _dafny.Sequence
}

func (OptDigest_Present) isOptDigest() {}

func (CompanionStruct_OptDigest_) Create_Present_(Digest _dafny.Sequence) OptDigest {
	return OptDigest{OptDigest_Present{Digest}}
}

func (_this OptDigest) Is_Present() bool {
	_, ok := _this.Get_().(OptDigest_Present)
	return ok
}

func (CompanionStruct_OptDigest_) Default() OptDigest {
	return Companion_OptDigest_.Create_Absent_()
}

func (_this OptDigest) Dtor_digest() _dafny.Sequence {
	return _this.Get_().(OptDigest_Present).Digest
}

func (_this OptDigest) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case OptDigest_Absent:
		{
			return "ReachabilityModel.OptDigest.Absent"
		}
	case OptDigest_Present:
		{
			return "ReachabilityModel.OptDigest.Present" + "(" + data.Digest.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this OptDigest) Equals(other OptDigest) bool {
	switch data1 := _this.Get_().(type) {
	case OptDigest_Absent:
		{
			_, ok := other.Get_().(OptDigest_Absent)
			return ok
		}
	case OptDigest_Present:
		{
			data2, ok := other.Get_().(OptDigest_Present)
			return ok && data1.Digest.Equals(data2.Digest)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this OptDigest) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(OptDigest)
	return ok && _this.Equals(typed)
}

func Type_OptDigest_() _dafny.TypeDescriptor {
	return type_OptDigest_{}
}

type type_OptDigest_ struct {
}

func (_this type_OptDigest_) Default() interface{} {
	return Companion_OptDigest_.Default()
}

func (_this type_OptDigest_) String() string {
	return "ReachabilityModel.OptDigest"
}
func (_this OptDigest) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = OptDigest{}

// End of datatype OptDigest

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

type Event_Recorded struct {
	Key    _dafny.Sequence
	Digest _dafny.Sequence
}

func (Event_Recorded) isEvent() {}

func (CompanionStruct_Event_) Create_Recorded_(Key _dafny.Sequence, Digest _dafny.Sequence) Event {
	return Event{Event_Recorded{Key, Digest}}
}

func (_this Event) Is_Recorded() bool {
	_, ok := _this.Get_().(Event_Recorded)
	return ok
}

type Event_Wired struct {
	Key    _dafny.Sequence
	Digest _dafny.Sequence
}

func (Event_Wired) isEvent() {}

func (CompanionStruct_Event_) Create_Wired_(Key _dafny.Sequence, Digest _dafny.Sequence) Event {
	return Event{Event_Wired{Key, Digest}}
}

func (_this Event) Is_Wired() bool {
	_, ok := _this.Get_().(Event_Wired)
	return ok
}

func (CompanionStruct_Event_) Default() Event {
	return Companion_Event_.Create_Recorded_(_dafny.EmptySeq, _dafny.EmptySeq)
}

func (_this Event) Dtor_key() _dafny.Sequence {
	switch data := _this.Get_().(type) {
	case Event_Recorded:
		return data.Key
	default:
		return data.(Event_Wired).Key
	}
}

func (_this Event) Dtor_digest() _dafny.Sequence {
	switch data := _this.Get_().(type) {
	case Event_Recorded:
		return data.Digest
	default:
		return data.(Event_Wired).Digest
	}
}

func (_this Event) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Event_Recorded:
		{
			return "ReachabilityModel.Event.Recorded" + "(" + data.Key.VerbatimString(true) + ", " + data.Digest.VerbatimString(true) + ")"
		}
	case Event_Wired:
		{
			return "ReachabilityModel.Event.Wired" + "(" + data.Key.VerbatimString(true) + ", " + data.Digest.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Event) Equals(other Event) bool {
	switch data1 := _this.Get_().(type) {
	case Event_Recorded:
		{
			data2, ok := other.Get_().(Event_Recorded)
			return ok && data1.Key.Equals(data2.Key) && data1.Digest.Equals(data2.Digest)
		}
	case Event_Wired:
		{
			data2, ok := other.Get_().(Event_Wired)
			return ok && data1.Key.Equals(data2.Key) && data1.Digest.Equals(data2.Digest)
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
	return "ReachabilityModel.Event"
}
func (_this Event) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Event{}

// End of datatype Event

// Definition of datatype Row
type Row struct {
	Data_Row_
}

func (_this Row) Get_() Data_Row_ {
	return _this.Data_Row_
}

type Data_Row_ interface {
	isRow()
}

type CompanionStruct_Row_ struct {
}

var Companion_Row_ = CompanionStruct_Row_{}

type Row_Row struct {
	Added _dafny.Sequence
	Wired OptDigest
}

func (Row_Row) isRow() {}

func (CompanionStruct_Row_) Create_Row_(Added _dafny.Sequence, Wired OptDigest) Row {
	return Row{Row_Row{Added, Wired}}
}

func (_this Row) Is_Row() bool {
	_, ok := _this.Get_().(Row_Row)
	return ok
}

func (CompanionStruct_Row_) Default() Row {
	return Companion_Row_.Create_Row_(_dafny.EmptySeq, Companion_OptDigest_.Default())
}

func (_this Row) Dtor_added() _dafny.Sequence {
	return _this.Get_().(Row_Row).Added
}

func (_this Row) Dtor_wired() OptDigest {
	return _this.Get_().(Row_Row).Wired
}

func (_this Row) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case Row_Row:
		{
			return "ReachabilityModel.Row.Row" + "(" + data.Added.VerbatimString(true) + ", " + _dafny.String(data.Wired) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this Row) Equals(other Row) bool {
	switch data1 := _this.Get_().(type) {
	case Row_Row:
		{
			data2, ok := other.Get_().(Row_Row)
			return ok && data1.Added.Equals(data2.Added) && data1.Wired.Equals(data2.Wired)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this Row) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(Row)
	return ok && _this.Equals(typed)
}

func Type_Row_() _dafny.TypeDescriptor {
	return type_Row_{}
}

type type_Row_ struct {
}

func (_this type_Row_) Default() interface{} {
	return Companion_Row_.Default()
}

func (_this type_Row_) String() string {
	return "ReachabilityModel.Row"
}
func (_this Row) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = Row{}

// End of datatype Row

// Definition of datatype FoldErr
type FoldErr struct {
	Data_FoldErr_
}

func (_this FoldErr) Get_() Data_FoldErr_ {
	return _this.Data_FoldErr_
}

type Data_FoldErr_ interface {
	isFoldErr()
}

type CompanionStruct_FoldErr_ struct {
}

var Companion_FoldErr_ = CompanionStruct_FoldErr_{}

type FoldErr_Conflict struct {
}

func (FoldErr_Conflict) isFoldErr() {}

func (CompanionStruct_FoldErr_) Create_Conflict_() FoldErr {
	return FoldErr{FoldErr_Conflict{}}
}

func (_this FoldErr) Is_Conflict() bool {
	_, ok := _this.Get_().(FoldErr_Conflict)
	return ok
}

type FoldErr_WiredBeforeRecorded struct {
}

func (FoldErr_WiredBeforeRecorded) isFoldErr() {}

func (CompanionStruct_FoldErr_) Create_WiredBeforeRecorded_() FoldErr {
	return FoldErr{FoldErr_WiredBeforeRecorded{}}
}

func (_this FoldErr) Is_WiredBeforeRecorded() bool {
	_, ok := _this.Get_().(FoldErr_WiredBeforeRecorded)
	return ok
}

func (CompanionStruct_FoldErr_) Default() FoldErr {
	return Companion_FoldErr_.Create_Conflict_()
}

func (_ CompanionStruct_FoldErr_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_FoldErr_.Create_Conflict_(), true
		case 1:
			return Companion_FoldErr_.Create_WiredBeforeRecorded_(), true
		default:
			return FoldErr{}, false
		}
	}
}

func (_this FoldErr) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case FoldErr_Conflict:
		{
			return "ReachabilityModel.FoldErr.Conflict"
		}
	case FoldErr_WiredBeforeRecorded:
		{
			return "ReachabilityModel.FoldErr.WiredBeforeRecorded"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this FoldErr) Equals(other FoldErr) bool {
	switch _this.Get_().(type) {
	case FoldErr_Conflict:
		{
			_, ok := other.Get_().(FoldErr_Conflict)
			return ok
		}
	case FoldErr_WiredBeforeRecorded:
		{
			_, ok := other.Get_().(FoldErr_WiredBeforeRecorded)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this FoldErr) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(FoldErr)
	return ok && _this.Equals(typed)
}

func Type_FoldErr_() _dafny.TypeDescriptor {
	return type_FoldErr_{}
}

type type_FoldErr_ struct {
}

func (_this type_FoldErr_) Default() interface{} {
	return Companion_FoldErr_.Default()
}

func (_this type_FoldErr_) String() string {
	return "ReachabilityModel.FoldErr"
}
func (_this FoldErr) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = FoldErr{}

// End of datatype FoldErr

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
	Rows _dafny.Map
}

func (FoldResult_FoldOk) isFoldResult() {}

func (CompanionStruct_FoldResult_) Create_FoldOk_(Rows _dafny.Map) FoldResult {
	return FoldResult{FoldResult_FoldOk{Rows}}
}

func (_this FoldResult) Is_FoldOk() bool {
	_, ok := _this.Get_().(FoldResult_FoldOk)
	return ok
}

type FoldResult_FoldErrResult struct {
	Err FoldErr
}

func (FoldResult_FoldErrResult) isFoldResult() {}

func (CompanionStruct_FoldResult_) Create_FoldErrResult_(Err FoldErr) FoldResult {
	return FoldResult{FoldResult_FoldErrResult{Err}}
}

func (_this FoldResult) Is_FoldErrResult() bool {
	_, ok := _this.Get_().(FoldResult_FoldErrResult)
	return ok
}

func (CompanionStruct_FoldResult_) Default() FoldResult {
	return Companion_FoldResult_.Create_FoldOk_(_dafny.EmptyMap)
}

func (_this FoldResult) Dtor_rows() _dafny.Map {
	return _this.Get_().(FoldResult_FoldOk).Rows
}

func (_this FoldResult) Dtor_err() FoldErr {
	return _this.Get_().(FoldResult_FoldErrResult).Err
}

func (_this FoldResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case FoldResult_FoldOk:
		{
			return "ReachabilityModel.FoldResult.FoldOk" + "(" + _dafny.String(data.Rows) + ")"
		}
	case FoldResult_FoldErrResult:
		{
			return "ReachabilityModel.FoldResult.FoldErrResult" + "(" + _dafny.String(data.Err) + ")"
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
			return ok && data1.Rows.Equals(data2.Rows)
		}
	case FoldResult_FoldErrResult:
		{
			data2, ok := other.Get_().(FoldResult_FoldErrResult)
			return ok && data1.Err.Equals(data2.Err)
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
	return "ReachabilityModel.FoldResult"
}
func (_this FoldResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = FoldResult{}

// End of datatype FoldResult

// Definition of datatype ObservedRow
type ObservedRow struct {
	Data_ObservedRow_
}

func (_this ObservedRow) Get_() Data_ObservedRow_ {
	return _this.Data_ObservedRow_
}

type Data_ObservedRow_ interface {
	isObservedRow()
}

type CompanionStruct_ObservedRow_ struct {
}

var Companion_ObservedRow_ = CompanionStruct_ObservedRow_{}

type ObservedRow_ObservedRow struct {
	RunId _dafny.Sequence
	Key   _dafny.Sequence
	Wired OptDigest
}

func (ObservedRow_ObservedRow) isObservedRow() {}

func (CompanionStruct_ObservedRow_) Create_ObservedRow_(RunId _dafny.Sequence, Key _dafny.Sequence, Wired OptDigest) ObservedRow {
	return ObservedRow{ObservedRow_ObservedRow{RunId, Key, Wired}}
}

func (_this ObservedRow) Is_ObservedRow() bool {
	_, ok := _this.Get_().(ObservedRow_ObservedRow)
	return ok
}

func (CompanionStruct_ObservedRow_) Default() ObservedRow {
	return Companion_ObservedRow_.Create_ObservedRow_(_dafny.EmptySeq, _dafny.EmptySeq, Companion_OptDigest_.Default())
}

func (_this ObservedRow) Dtor_runId() _dafny.Sequence {
	return _this.Get_().(ObservedRow_ObservedRow).RunId
}

func (_this ObservedRow) Dtor_key() _dafny.Sequence {
	return _this.Get_().(ObservedRow_ObservedRow).Key
}

func (_this ObservedRow) Dtor_wired() OptDigest {
	return _this.Get_().(ObservedRow_ObservedRow).Wired
}

func (_this ObservedRow) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ObservedRow_ObservedRow:
		{
			return "ReachabilityModel.ObservedRow.ObservedRow" + "(" + data.RunId.VerbatimString(true) + ", " + data.Key.VerbatimString(true) + ", " + _dafny.String(data.Wired) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ObservedRow) Equals(other ObservedRow) bool {
	switch data1 := _this.Get_().(type) {
	case ObservedRow_ObservedRow:
		{
			data2, ok := other.Get_().(ObservedRow_ObservedRow)
			return ok && data1.RunId.Equals(data2.RunId) && data1.Key.Equals(data2.Key) && data1.Wired.Equals(data2.Wired)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ObservedRow) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ObservedRow)
	return ok && _this.Equals(typed)
}

func Type_ObservedRow_() _dafny.TypeDescriptor {
	return type_ObservedRow_{}
}

type type_ObservedRow_ struct {
}

func (_this type_ObservedRow_) Default() interface{} {
	return Companion_ObservedRow_.Default()
}

func (_this type_ObservedRow_) String() string {
	return "ReachabilityModel.ObservedRow"
}
func (_this ObservedRow) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ObservedRow{}

// End of datatype ObservedRow

// Definition of datatype ExpectedEntry
type ExpectedEntry struct {
	Data_ExpectedEntry_
}

func (_this ExpectedEntry) Get_() Data_ExpectedEntry_ {
	return _this.Data_ExpectedEntry_
}

type Data_ExpectedEntry_ interface {
	isExpectedEntry()
}

type CompanionStruct_ExpectedEntry_ struct {
}

var Companion_ExpectedEntry_ = CompanionStruct_ExpectedEntry_{}

type ExpectedEntry_ExpectedEntry struct {
	Key    _dafny.Sequence
	Digest _dafny.Sequence
}

func (ExpectedEntry_ExpectedEntry) isExpectedEntry() {}

func (CompanionStruct_ExpectedEntry_) Create_ExpectedEntry_(Key _dafny.Sequence, Digest _dafny.Sequence) ExpectedEntry {
	return ExpectedEntry{ExpectedEntry_ExpectedEntry{Key, Digest}}
}

func (_this ExpectedEntry) Is_ExpectedEntry() bool {
	_, ok := _this.Get_().(ExpectedEntry_ExpectedEntry)
	return ok
}

func (CompanionStruct_ExpectedEntry_) Default() ExpectedEntry {
	return Companion_ExpectedEntry_.Create_ExpectedEntry_(_dafny.EmptySeq, _dafny.EmptySeq)
}

func (_this ExpectedEntry) Dtor_key() _dafny.Sequence {
	return _this.Get_().(ExpectedEntry_ExpectedEntry).Key
}

func (_this ExpectedEntry) Dtor_digest() _dafny.Sequence {
	return _this.Get_().(ExpectedEntry_ExpectedEntry).Digest
}

func (_this ExpectedEntry) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ExpectedEntry_ExpectedEntry:
		{
			return "ReachabilityModel.ExpectedEntry.ExpectedEntry" + "(" + data.Key.VerbatimString(true) + ", " + data.Digest.VerbatimString(true) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ExpectedEntry) Equals(other ExpectedEntry) bool {
	switch data1 := _this.Get_().(type) {
	case ExpectedEntry_ExpectedEntry:
		{
			data2, ok := other.Get_().(ExpectedEntry_ExpectedEntry)
			return ok && data1.Key.Equals(data2.Key) && data1.Digest.Equals(data2.Digest)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ExpectedEntry) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ExpectedEntry)
	return ok && _this.Equals(typed)
}

func Type_ExpectedEntry_() _dafny.TypeDescriptor {
	return type_ExpectedEntry_{}
}

type type_ExpectedEntry_ struct {
}

func (_this type_ExpectedEntry_) Default() interface{} {
	return Companion_ExpectedEntry_.Default()
}

func (_this type_ExpectedEntry_) String() string {
	return "ReachabilityModel.ExpectedEntry"
}
func (_this ExpectedEntry) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ExpectedEntry{}

// End of datatype ExpectedEntry

// Definition of datatype ClosureErr
type ClosureErr struct {
	Data_ClosureErr_
}

func (_this ClosureErr) Get_() Data_ClosureErr_ {
	return _this.Data_ClosureErr_
}

type Data_ClosureErr_ interface {
	isClosureErr()
}

type CompanionStruct_ClosureErr_ struct {
}

var Companion_ClosureErr_ = CompanionStruct_ClosureErr_{}

type ClosureErr_ExpectedAbsent struct {
}

func (ClosureErr_ExpectedAbsent) isClosureErr() {}

func (CompanionStruct_ClosureErr_) Create_ExpectedAbsent_() ClosureErr {
	return ClosureErr{ClosureErr_ExpectedAbsent{}}
}

func (_this ClosureErr) Is_ExpectedAbsent() bool {
	_, ok := _this.Get_().(ClosureErr_ExpectedAbsent)
	return ok
}

type ClosureErr_DuplicateExpected struct {
}

func (ClosureErr_DuplicateExpected) isClosureErr() {}

func (CompanionStruct_ClosureErr_) Create_DuplicateExpected_() ClosureErr {
	return ClosureErr{ClosureErr_DuplicateExpected{}}
}

func (_this ClosureErr) Is_DuplicateExpected() bool {
	_, ok := _this.Get_().(ClosureErr_DuplicateExpected)
	return ok
}

type ClosureErr_RunMismatch struct {
}

func (ClosureErr_RunMismatch) isClosureErr() {}

func (CompanionStruct_ClosureErr_) Create_RunMismatch_() ClosureErr {
	return ClosureErr{ClosureErr_RunMismatch{}}
}

func (_this ClosureErr) Is_RunMismatch() bool {
	_, ok := _this.Get_().(ClosureErr_RunMismatch)
	return ok
}

type ClosureErr_UnexpectedKey struct {
}

func (ClosureErr_UnexpectedKey) isClosureErr() {}

func (CompanionStruct_ClosureErr_) Create_UnexpectedKey_() ClosureErr {
	return ClosureErr{ClosureErr_UnexpectedKey{}}
}

func (_this ClosureErr) Is_UnexpectedKey() bool {
	_, ok := _this.Get_().(ClosureErr_UnexpectedKey)
	return ok
}

type ClosureErr_DuplicateRow struct {
}

func (ClosureErr_DuplicateRow) isClosureErr() {}

func (CompanionStruct_ClosureErr_) Create_DuplicateRow_() ClosureErr {
	return ClosureErr{ClosureErr_DuplicateRow{}}
}

func (_this ClosureErr) Is_DuplicateRow() bool {
	_, ok := _this.Get_().(ClosureErr_DuplicateRow)
	return ok
}

func (CompanionStruct_ClosureErr_) Default() ClosureErr {
	return Companion_ClosureErr_.Create_ExpectedAbsent_()
}

func (_ CompanionStruct_ClosureErr_) AllSingletonConstructors() _dafny.Iterator {
	i := -1
	return func() (interface{}, bool) {
		i++
		switch i {
		case 0:
			return Companion_ClosureErr_.Create_ExpectedAbsent_(), true
		case 1:
			return Companion_ClosureErr_.Create_DuplicateExpected_(), true
		case 2:
			return Companion_ClosureErr_.Create_RunMismatch_(), true
		case 3:
			return Companion_ClosureErr_.Create_UnexpectedKey_(), true
		case 4:
			return Companion_ClosureErr_.Create_DuplicateRow_(), true
		default:
			return ClosureErr{}, false
		}
	}
}

func (_this ClosureErr) String() string {
	switch _this.Get_().(type) {
	case nil:
		return "null"
	case ClosureErr_ExpectedAbsent:
		{
			return "ReachabilityModel.ClosureErr.ExpectedAbsent"
		}
	case ClosureErr_DuplicateExpected:
		{
			return "ReachabilityModel.ClosureErr.DuplicateExpected"
		}
	case ClosureErr_RunMismatch:
		{
			return "ReachabilityModel.ClosureErr.RunMismatch"
		}
	case ClosureErr_UnexpectedKey:
		{
			return "ReachabilityModel.ClosureErr.UnexpectedKey"
		}
	case ClosureErr_DuplicateRow:
		{
			return "ReachabilityModel.ClosureErr.DuplicateRow"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ClosureErr) Equals(other ClosureErr) bool {
	switch _this.Get_().(type) {
	case ClosureErr_ExpectedAbsent:
		{
			_, ok := other.Get_().(ClosureErr_ExpectedAbsent)
			return ok
		}
	case ClosureErr_DuplicateExpected:
		{
			_, ok := other.Get_().(ClosureErr_DuplicateExpected)
			return ok
		}
	case ClosureErr_RunMismatch:
		{
			_, ok := other.Get_().(ClosureErr_RunMismatch)
			return ok
		}
	case ClosureErr_UnexpectedKey:
		{
			_, ok := other.Get_().(ClosureErr_UnexpectedKey)
			return ok
		}
	case ClosureErr_DuplicateRow:
		{
			_, ok := other.Get_().(ClosureErr_DuplicateRow)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ClosureErr) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ClosureErr)
	return ok && _this.Equals(typed)
}

func Type_ClosureErr_() _dafny.TypeDescriptor {
	return type_ClosureErr_{}
}

type type_ClosureErr_ struct {
}

func (_this type_ClosureErr_) Default() interface{} {
	return Companion_ClosureErr_.Default()
}

func (_this type_ClosureErr_) String() string {
	return "ReachabilityModel.ClosureErr"
}
func (_this ClosureErr) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ClosureErr{}

// End of datatype ClosureErr

// Definition of datatype ClosureResult
type ClosureResult struct {
	Data_ClosureResult_
}

func (_this ClosureResult) Get_() Data_ClosureResult_ {
	return _this.Data_ClosureResult_
}

type Data_ClosureResult_ interface {
	isClosureResult()
}

type CompanionStruct_ClosureResult_ struct {
}

var Companion_ClosureResult_ = CompanionStruct_ClosureResult_{}

type ClosureResult_ClosureOk struct {
	Unresolved _dafny.Set
}

func (ClosureResult_ClosureOk) isClosureResult() {}

func (CompanionStruct_ClosureResult_) Create_ClosureOk_(Unresolved _dafny.Set) ClosureResult {
	return ClosureResult{ClosureResult_ClosureOk{Unresolved}}
}

func (_this ClosureResult) Is_ClosureOk() bool {
	_, ok := _this.Get_().(ClosureResult_ClosureOk)
	return ok
}

type ClosureResult_ClosureErrResult struct {
	Err ClosureErr
}

func (ClosureResult_ClosureErrResult) isClosureResult() {}

func (CompanionStruct_ClosureResult_) Create_ClosureErrResult_(Err ClosureErr) ClosureResult {
	return ClosureResult{ClosureResult_ClosureErrResult{Err}}
}

func (_this ClosureResult) Is_ClosureErrResult() bool {
	_, ok := _this.Get_().(ClosureResult_ClosureErrResult)
	return ok
}

func (CompanionStruct_ClosureResult_) Default() ClosureResult {
	return Companion_ClosureResult_.Create_ClosureOk_(_dafny.EmptySet)
}

func (_this ClosureResult) Dtor_unresolved() _dafny.Set {
	return _this.Get_().(ClosureResult_ClosureOk).Unresolved
}

func (_this ClosureResult) Dtor_err() ClosureErr {
	return _this.Get_().(ClosureResult_ClosureErrResult).Err
}

func (_this ClosureResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ClosureResult_ClosureOk:
		{
			return "ReachabilityModel.ClosureResult.ClosureOk" + "(" + _dafny.String(data.Unresolved) + ")"
		}
	case ClosureResult_ClosureErrResult:
		{
			return "ReachabilityModel.ClosureResult.ClosureErrResult" + "(" + _dafny.String(data.Err) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ClosureResult) Equals(other ClosureResult) bool {
	switch data1 := _this.Get_().(type) {
	case ClosureResult_ClosureOk:
		{
			data2, ok := other.Get_().(ClosureResult_ClosureOk)
			return ok && data1.Unresolved.Equals(data2.Unresolved)
		}
	case ClosureResult_ClosureErrResult:
		{
			data2, ok := other.Get_().(ClosureResult_ClosureErrResult)
			return ok && data1.Err.Equals(data2.Err)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ClosureResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ClosureResult)
	return ok && _this.Equals(typed)
}

func Type_ClosureResult_() _dafny.TypeDescriptor {
	return type_ClosureResult_{}
}

type type_ClosureResult_ struct {
}

func (_this type_ClosureResult_) Default() interface{} {
	return Companion_ClosureResult_.Default()
}

func (_this type_ClosureResult_) String() string {
	return "ReachabilityModel.ClosureResult"
}
func (_this ClosureResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ClosureResult{}

// End of datatype ClosureResult

// Definition of datatype ExpectedMapResult
type ExpectedMapResult struct {
	Data_ExpectedMapResult_
}

func (_this ExpectedMapResult) Get_() Data_ExpectedMapResult_ {
	return _this.Data_ExpectedMapResult_
}

type Data_ExpectedMapResult_ interface {
	isExpectedMapResult()
}

type CompanionStruct_ExpectedMapResult_ struct {
}

var Companion_ExpectedMapResult_ = CompanionStruct_ExpectedMapResult_{}

type ExpectedMapResult_ExpMapOk struct {
	Entries _dafny.Map
}

func (ExpectedMapResult_ExpMapOk) isExpectedMapResult() {}

func (CompanionStruct_ExpectedMapResult_) Create_ExpMapOk_(Entries _dafny.Map) ExpectedMapResult {
	return ExpectedMapResult{ExpectedMapResult_ExpMapOk{Entries}}
}

func (_this ExpectedMapResult) Is_ExpMapOk() bool {
	_, ok := _this.Get_().(ExpectedMapResult_ExpMapOk)
	return ok
}

type ExpectedMapResult_ExpMapDup struct {
}

func (ExpectedMapResult_ExpMapDup) isExpectedMapResult() {}

func (CompanionStruct_ExpectedMapResult_) Create_ExpMapDup_() ExpectedMapResult {
	return ExpectedMapResult{ExpectedMapResult_ExpMapDup{}}
}

func (_this ExpectedMapResult) Is_ExpMapDup() bool {
	_, ok := _this.Get_().(ExpectedMapResult_ExpMapDup)
	return ok
}

func (CompanionStruct_ExpectedMapResult_) Default() ExpectedMapResult {
	return Companion_ExpectedMapResult_.Create_ExpMapOk_(_dafny.EmptyMap)
}

func (_this ExpectedMapResult) Dtor_entries() _dafny.Map {
	return _this.Get_().(ExpectedMapResult_ExpMapOk).Entries
}

func (_this ExpectedMapResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ExpectedMapResult_ExpMapOk:
		{
			return "ReachabilityModel.ExpectedMapResult.ExpMapOk" + "(" + _dafny.String(data.Entries) + ")"
		}
	case ExpectedMapResult_ExpMapDup:
		{
			return "ReachabilityModel.ExpectedMapResult.ExpMapDup"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ExpectedMapResult) Equals(other ExpectedMapResult) bool {
	switch data1 := _this.Get_().(type) {
	case ExpectedMapResult_ExpMapOk:
		{
			data2, ok := other.Get_().(ExpectedMapResult_ExpMapOk)
			return ok && data1.Entries.Equals(data2.Entries)
		}
	case ExpectedMapResult_ExpMapDup:
		{
			_, ok := other.Get_().(ExpectedMapResult_ExpMapDup)
			return ok
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ExpectedMapResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ExpectedMapResult)
	return ok && _this.Equals(typed)
}

func Type_ExpectedMapResult_() _dafny.TypeDescriptor {
	return type_ExpectedMapResult_{}
}

type type_ExpectedMapResult_ struct {
}

func (_this type_ExpectedMapResult_) Default() interface{} {
	return Companion_ExpectedMapResult_.Default()
}

func (_this type_ExpectedMapResult_) String() string {
	return "ReachabilityModel.ExpectedMapResult"
}
func (_this ExpectedMapResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ExpectedMapResult{}

// End of datatype ExpectedMapResult

// Definition of datatype ObservedMapResult
type ObservedMapResult struct {
	Data_ObservedMapResult_
}

func (_this ObservedMapResult) Get_() Data_ObservedMapResult_ {
	return _this.Data_ObservedMapResult_
}

type Data_ObservedMapResult_ interface {
	isObservedMapResult()
}

type CompanionStruct_ObservedMapResult_ struct {
}

var Companion_ObservedMapResult_ = CompanionStruct_ObservedMapResult_{}

type ObservedMapResult_ObsMapOk struct {
	Rows _dafny.Map
}

func (ObservedMapResult_ObsMapOk) isObservedMapResult() {}

func (CompanionStruct_ObservedMapResult_) Create_ObsMapOk_(Rows _dafny.Map) ObservedMapResult {
	return ObservedMapResult{ObservedMapResult_ObsMapOk{Rows}}
}

func (_this ObservedMapResult) Is_ObsMapOk() bool {
	_, ok := _this.Get_().(ObservedMapResult_ObsMapOk)
	return ok
}

type ObservedMapResult_ObsMapErr struct {
	Err ClosureErr
}

func (ObservedMapResult_ObsMapErr) isObservedMapResult() {}

func (CompanionStruct_ObservedMapResult_) Create_ObsMapErr_(Err ClosureErr) ObservedMapResult {
	return ObservedMapResult{ObservedMapResult_ObsMapErr{Err}}
}

func (_this ObservedMapResult) Is_ObsMapErr() bool {
	_, ok := _this.Get_().(ObservedMapResult_ObsMapErr)
	return ok
}

func (CompanionStruct_ObservedMapResult_) Default() ObservedMapResult {
	return Companion_ObservedMapResult_.Create_ObsMapOk_(_dafny.EmptyMap)
}

func (_this ObservedMapResult) Dtor_rows() _dafny.Map {
	return _this.Get_().(ObservedMapResult_ObsMapOk).Rows
}

func (_this ObservedMapResult) Dtor_err() ClosureErr {
	return _this.Get_().(ObservedMapResult_ObsMapErr).Err
}

func (_this ObservedMapResult) String() string {
	switch data := _this.Get_().(type) {
	case nil:
		return "null"
	case ObservedMapResult_ObsMapOk:
		{
			return "ReachabilityModel.ObservedMapResult.ObsMapOk" + "(" + _dafny.String(data.Rows) + ")"
		}
	case ObservedMapResult_ObsMapErr:
		{
			return "ReachabilityModel.ObservedMapResult.ObsMapErr" + "(" + _dafny.String(data.Err) + ")"
		}
	default:
		{
			return "<unexpected>"
		}
	}
}

func (_this ObservedMapResult) Equals(other ObservedMapResult) bool {
	switch data1 := _this.Get_().(type) {
	case ObservedMapResult_ObsMapOk:
		{
			data2, ok := other.Get_().(ObservedMapResult_ObsMapOk)
			return ok && data1.Rows.Equals(data2.Rows)
		}
	case ObservedMapResult_ObsMapErr:
		{
			data2, ok := other.Get_().(ObservedMapResult_ObsMapErr)
			return ok && data1.Err.Equals(data2.Err)
		}
	default:
		{
			return false // unexpected
		}
	}
}

func (_this ObservedMapResult) EqualsGeneric(other interface{}) bool {
	typed, ok := other.(ObservedMapResult)
	return ok && _this.Equals(typed)
}

func Type_ObservedMapResult_() _dafny.TypeDescriptor {
	return type_ObservedMapResult_{}
}

type type_ObservedMapResult_ struct {
}

func (_this type_ObservedMapResult_) Default() interface{} {
	return Companion_ObservedMapResult_.Default()
}

func (_this type_ObservedMapResult_) String() string {
	return "ReachabilityModel.ObservedMapResult"
}
func (_this ObservedMapResult) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = ObservedMapResult{}

// End of datatype ObservedMapResult
