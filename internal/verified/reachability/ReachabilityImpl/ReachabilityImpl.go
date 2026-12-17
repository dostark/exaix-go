// Package ReachabilityImpl
// Dafny module ReachabilityImpl compiled into Go

package ReachabilityImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_ReachabilityModel "github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_ReachabilityModel.Dummy__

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
	return "ReachabilityImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) FoldLedger(events _dafny.Sequence) m_ReachabilityModel.FoldResult {
	var r m_ReachabilityModel.FoldResult = m_ReachabilityModel.Companion_FoldResult_.Default()
	_ = r
	var _0_rows _dafny.Map
	_ = _0_rows
	_0_rows = _dafny.NewMapBuilder().ToMap()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((events).Cardinality())) < 0 {
		var _2_ev m_ReachabilityModel.Event
		_ = _2_ev
		_2_ev = (events).Select((_1_i).Uint32()).(m_ReachabilityModel.Event)
		var _source0 m_ReachabilityModel.Event = _2_ev
		_ = _source0
		{
			{
				if _source0.Is_Recorded() {
					var _3_key _dafny.Sequence = _source0.Get_().(m_ReachabilityModel.Event_Recorded).Key
					_ = _3_key
					var _4_digest _dafny.Sequence = _source0.Get_().(m_ReachabilityModel.Event_Recorded).Digest
					_ = _4_digest
					if !(_0_rows).Contains(_3_key) {
						_0_rows = (_0_rows).Update(_3_key, m_ReachabilityModel.Companion_Row_.Create_Row_(_4_digest, m_ReachabilityModel.Companion_OptDigest_.Create_Absent_()))
					} else if !_dafny.Companion_Sequence_.Equal(((_0_rows).Get(_3_key).(m_ReachabilityModel.Row)).Dtor_added(), _4_digest) {
						r = m_ReachabilityModel.Companion_FoldResult_.Create_FoldErrResult_(m_ReachabilityModel.Companion_FoldErr_.Create_Conflict_())
						return r
					}
					goto Lmatch0
				}
			}
			{
				var _5_key _dafny.Sequence = _source0.Get_().(m_ReachabilityModel.Event_Wired).Key
				_ = _5_key
				var _6_digest _dafny.Sequence = _source0.Get_().(m_ReachabilityModel.Event_Wired).Digest
				_ = _6_digest
				if !(_0_rows).Contains(_5_key) {
					r = m_ReachabilityModel.Companion_FoldResult_.Create_FoldErrResult_(m_ReachabilityModel.Companion_FoldErr_.Create_WiredBeforeRecorded_())
					return r
				} else {
					var _source1 m_ReachabilityModel.OptDigest = ((_0_rows).Get(_5_key).(m_ReachabilityModel.Row)).Dtor_wired()
					_ = _source1
					{
						{
							if _source1.Is_Absent() {
								_0_rows = (_0_rows).Update(_5_key, m_ReachabilityModel.Companion_Row_.Create_Row_(((_0_rows).Get(_5_key).(m_ReachabilityModel.Row)).Dtor_added(), m_ReachabilityModel.Companion_OptDigest_.Create_Present_(_6_digest)))
								goto Lmatch1
							}
						}
						{
							var _7_existing _dafny.Sequence = _source1.Get_().(m_ReachabilityModel.OptDigest_Present).Digest
							_ = _7_existing
							if !_dafny.Companion_Sequence_.Equal(_7_existing, _6_digest) {
								r = m_ReachabilityModel.Companion_FoldResult_.Create_FoldErrResult_(m_ReachabilityModel.Companion_FoldErr_.Create_Conflict_())
								return r
							}
						}
						goto Lmatch1
					}
				Lmatch1:
				}
			}
			goto Lmatch0
		}
	Lmatch0:
		_1_i = (_1_i).Plus(_dafny.One)
	}
	r = m_ReachabilityModel.Companion_FoldResult_.Create_FoldOk_(_0_rows)
	return r
}
func (_static *CompanionStruct_Default___) CheckClosure(verified bool, expectedRun _dafny.Sequence, rows _dafny.Sequence, expected _dafny.Sequence) m_ReachabilityModel.ClosureResult {
	var r m_ReachabilityModel.ClosureResult = m_ReachabilityModel.Companion_ClosureResult_.Default()
	_ = r
	if !(verified) {
		r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureErrResult_(m_ReachabilityModel.Companion_ClosureErr_.Create_ExpectedAbsent_())
		return r
	}
	var _0_expMap _dafny.Map
	_ = _0_expMap
	_0_expMap = _dafny.NewMapBuilder().ToMap()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((expected).Cardinality())) < 0 {
		var _2_entry m_ReachabilityModel.ExpectedEntry
		_ = _2_entry
		_2_entry = (expected).Select((_1_i).Uint32()).(m_ReachabilityModel.ExpectedEntry)
		if (_0_expMap).Contains((_2_entry).Dtor_key()) {
			r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureErrResult_(m_ReachabilityModel.Companion_ClosureErr_.Create_DuplicateExpected_())
			return r
		}
		_0_expMap = (_0_expMap).Update((_2_entry).Dtor_key(), (_2_entry).Dtor_digest())
		_1_i = (_1_i).Plus(_dafny.One)
	}
	var _3_obs _dafny.Map
	_ = _3_obs
	_3_obs = _dafny.NewMapBuilder().ToMap()
	var _4_j _dafny.Int
	_ = _4_j
	_4_j = _dafny.Zero
	for (_4_j).Cmp(_dafny.IntOfUint32((rows).Cardinality())) < 0 {
		var _5_row m_ReachabilityModel.ObservedRow
		_ = _5_row
		_5_row = (rows).Select((_4_j).Uint32()).(m_ReachabilityModel.ObservedRow)
		if !_dafny.Companion_Sequence_.Equal((_5_row).Dtor_runId(), expectedRun) {
			r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureErrResult_(m_ReachabilityModel.Companion_ClosureErr_.Create_RunMismatch_())
			return r
		}
		if !(_0_expMap).Contains((_5_row).Dtor_key()) {
			r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureErrResult_(m_ReachabilityModel.Companion_ClosureErr_.Create_UnexpectedKey_())
			return r
		}
		if (_3_obs).Contains((_5_row).Dtor_key()) {
			r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureErrResult_(m_ReachabilityModel.Companion_ClosureErr_.Create_DuplicateRow_())
			return r
		}
		_3_obs = (_3_obs).Update((_5_row).Dtor_key(), _5_row)
		_4_j = (_4_j).Plus(_dafny.One)
	}
	var _6_unresolved _dafny.Set
	_ = _6_unresolved
	_6_unresolved = _dafny.SetOf()
	var _7_k _dafny.Int
	_ = _7_k
	_7_k = _dafny.Zero
	for (_7_k).Cmp(_dafny.IntOfUint32((expected).Cardinality())) < 0 {
		var _8_key _dafny.Sequence
		_ = _8_key
		_8_key = ((expected).Select((_7_k).Uint32()).(m_ReachabilityModel.ExpectedEntry)).Dtor_key()
		if (!(_3_obs).Contains(_8_key)) || (!(((_3_obs).Get(_8_key).(m_ReachabilityModel.ObservedRow)).Dtor_wired()).Equals(m_ReachabilityModel.Companion_OptDigest_.Create_Present_((_0_expMap).Get(_8_key).(_dafny.Sequence)))) {
			_6_unresolved = (_6_unresolved).Union(_dafny.SetOf(_8_key))
		}
		_7_k = (_7_k).Plus(_dafny.One)
	}
	r = m_ReachabilityModel.Companion_ClosureResult_.Create_ClosureOk_(_6_unresolved)
	return r
}
func (_static *CompanionStruct_Default___) FoldLedgerPre(events _dafny.Sequence) bool {
	return true
}
func (_static *CompanionStruct_Default___) CheckClosurePre(verified bool, expectedRun _dafny.Sequence, rows _dafny.Sequence, expected _dafny.Sequence) bool {
	return true
}

// End of class Default__
