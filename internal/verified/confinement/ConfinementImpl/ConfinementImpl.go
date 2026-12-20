// Package ConfinementImpl
// Dafny module ConfinementImpl compiled into Go

package ConfinementImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_ConfinementModel "github.com/dostark/exaix-go/internal/verified/confinement/ConfinementModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_ConfinementModel.Dummy__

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
	return "ConfinementImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) ConfinePath(input m_ConfinementModel.Input, expectedAlias _dafny.Sequence) m_ConfinementModel.ConfineResult {
	var r m_ConfinementModel.ConfineResult = m_ConfinementModel.Companion_ConfineResult_.Default()
	_ = r
	if (input).Dtor_absolute() {
		r = m_ConfinementModel.Companion_ConfineResult_.Create_Denied_()
		return r
	}
	var _0_aliasAllowed bool
	_ = _0_aliasAllowed
	var _source0 m_ConfinementModel.OptAlias = (input).Dtor_pathAlias()
	_ = _source0
	{
		{
			if _source0.Is_NoAlias() {
				_0_aliasAllowed = true
				goto Lmatch0
			}
		}
		{
			var _1_alias _dafny.Sequence = _source0.Get_().(m_ConfinementModel.OptAlias_SomeAlias).Value
			_ = _1_alias
			_0_aliasAllowed = _dafny.Companion_Sequence_.Equal(_1_alias, expectedAlias)
		}
		goto Lmatch0
	}
Lmatch0:
	if !(_0_aliasAllowed) {
		r = m_ConfinementModel.Companion_ConfineResult_.Create_Denied_()
		return r
	}
	var _2_segments _dafny.Sequence
	_ = _2_segments
	_2_segments = (input).Dtor_segments()
	var _3_safe bool
	_ = _3_safe
	_3_safe = true
	var _4_hasDotDot bool
	_ = _4_hasDotDot
	_4_hasDotDot = false
	var _5_kept _dafny.Sequence
	_ = _5_kept
	_5_kept = _dafny.SeqOf()
	var _6_i _dafny.Int
	_ = _6_i
	_6_i = _dafny.Zero
	for (_6_i).Cmp(_dafny.IntOfUint32((_2_segments).Cardinality())) < 0 {
		var _7_seg m_ConfinementModel.Segment
		_ = _7_seg
		_7_seg = (_2_segments).Select((_6_i).Uint32()).(m_ConfinementModel.Segment)
		var _8_segSafe bool
		_ = _8_segSafe
		var _source1 m_ConfinementModel.Segment = _7_seg
		_ = _source1
		{
			{
				if _source1.Is_Name() {
					var _9_text _dafny.Sequence = _source1.Get_().(m_ConfinementModel.Segment_Name).Text
					_ = _9_text
					_8_segSafe = ((!_dafny.Companion_Sequence_.Equal(_9_text, _dafny.UnicodeSeqOfUtf8Bytes(""))) && (!_dafny.Companion_Sequence_.Equal(_9_text, _dafny.UnicodeSeqOfUtf8Bytes(".")))) && (!_dafny.Companion_Sequence_.Equal(_9_text, _dafny.UnicodeSeqOfUtf8Bytes("..")))
					goto Lmatch1
				}
			}
			{
				_8_segSafe = true
			}
			goto Lmatch1
		}
	Lmatch1:
		if !(_8_segSafe) {
			_3_safe = false
		}
		if (_7_seg).Equals(m_ConfinementModel.Companion_Segment_.Create_DotDot_()) {
			_4_hasDotDot = true
		}
		if !(_7_seg).Equals(m_ConfinementModel.Companion_Segment_.Create_Dot_()) {
			_5_kept = _dafny.Companion_Sequence_.Concatenate(_5_kept, _dafny.SeqOf(_7_seg))
		}
		_6_i = (_6_i).Plus(_dafny.One)
	}
	if (!(_3_safe)) || (_4_hasDotDot) {
		r = m_ConfinementModel.Companion_ConfineResult_.Create_Denied_()
		return r
	}
	if ((_dafny.IntOfUint32((_5_kept).Cardinality())).Sign() == 1) && (((_5_kept).Select(0).(m_ConfinementModel.Segment)).Equals(m_ConfinementModel.Companion_Segment_.Create_Empty_())) {
		if (_dafny.IntOfUint32((_5_kept).Cardinality())).Cmp(_dafny.One) == 0 {
			r = m_ConfinementModel.Companion_ConfineResult_.Create_Relative_(_dafny.SeqOf())
		} else {
			r = m_ConfinementModel.Companion_ConfineResult_.Create_Denied_()
		}
		return r
	}
	var _10_acc _dafny.Sequence
	_ = _10_acc
	_10_acc = _dafny.SeqOf()
	var _11_j _dafny.Int
	_ = _11_j
	_11_j = _dafny.Zero
	for (_11_j).Cmp(_dafny.IntOfUint32((_5_kept).Cardinality())) < 0 {
		var _source2 m_ConfinementModel.Segment = (_5_kept).Select((_11_j).Uint32()).(m_ConfinementModel.Segment)
		_ = _source2
		{
			{
				if _source2.Is_Name() {
					var _12_text _dafny.Sequence = _source2.Get_().(m_ConfinementModel.Segment_Name).Text
					_ = _12_text
					_10_acc = _dafny.Companion_Sequence_.Concatenate(_10_acc, _dafny.SeqOf(_12_text))
					goto Lmatch2
				}
			}
			{
				if _source2.Is_Empty() {
					goto Lmatch2
				}
			}
			{
				if _source2.Is_Dot() {
					goto Lmatch2
				}
			}
			{
			}
			goto Lmatch2
		}
	Lmatch2:
		_11_j = (_11_j).Plus(_dafny.One)
	}
	var _13_final _dafny.Sequence
	_ = _13_final
	_13_final = _10_acc
	if (((_dafny.IntOfUint32((_5_kept).Cardinality())).Sign() == 1) && (((_5_kept).Select(((_dafny.IntOfUint32((_5_kept).Cardinality())).Minus(_dafny.One)).Uint32()).(m_ConfinementModel.Segment)).Equals(m_ConfinementModel.Companion_Segment_.Create_Empty_()))) && ((_dafny.IntOfUint32((_10_acc).Cardinality())).Sign() == 1) {
		_13_final = _dafny.Companion_Sequence_.Concatenate(_10_acc, _dafny.SeqOf(_dafny.UnicodeSeqOfUtf8Bytes("")))
	}
	r = m_ConfinementModel.Companion_ConfineResult_.Create_Relative_(_13_final)
	return r
}
func (_static *CompanionStruct_Default___) ConfinePathPre(input m_ConfinementModel.Input, expectedAlias _dafny.Sequence) bool {
	return true
}

// End of class Default__
