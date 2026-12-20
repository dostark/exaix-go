// Package ToolOfferImpl
// Dafny module ToolOfferImpl compiled into Go

package ToolOfferImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_ToolOfferModel "github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_ToolOfferModel.Dummy__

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
	return "ToolOfferImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) ResolveOffer(catalog _dafny.Set, access _dafny.Set, skillTools _dafny.Set, ported _dafny.Set) m_ToolOfferModel.Offer {
	var r m_ToolOfferModel.Offer = m_ToolOfferModel.Companion_Offer_.Default()
	_ = r
	var _0_offered _dafny.Set
	_ = _0_offered
	_0_offered = func() _dafny.Set {
		var _coll0 = _dafny.NewBuilder()
		_ = _coll0
		for _iter0 := _dafny.Iterate((catalog).Elements()); ; {
			_compr_0, _ok0 := _iter0()
			if !_ok0 {
				break
			}
			var _1_t _dafny.Sequence
			_1_t = interface{}(_compr_0).(_dafny.Sequence)
			if ((((catalog).Contains(_1_t)) && ((access).Contains(_1_t))) && ((((skillTools).Cardinality()).Sign() == 0) || ((skillTools).Contains(_1_t)))) && ((ported).Contains(_1_t)) {
				_coll0.Add(_1_t)
			}
		}
		return _coll0.ToSet()
	}()
	var _2_unported _dafny.Set
	_ = _2_unported
	_2_unported = func() _dafny.Set {
		var _coll1 = _dafny.NewBuilder()
		_ = _coll1
		for _iter1 := _dafny.Iterate((catalog).Elements()); ; {
			_compr_1, _ok1 := _iter1()
			if !_ok1 {
				break
			}
			var _3_t _dafny.Sequence
			_3_t = interface{}(_compr_1).(_dafny.Sequence)
			if ((((catalog).Contains(_3_t)) && ((access).Contains(_3_t))) && ((((skillTools).Cardinality()).Sign() == 0) || ((skillTools).Contains(_3_t)))) && (!(ported).Contains(_3_t)) {
				_coll1.Add(_3_t)
			}
		}
		return _coll1.ToSet()
	}()
	r = m_ToolOfferModel.Companion_Offer_.Create_Offer_(_0_offered, _2_unported)
	return r
}
func (_static *CompanionStruct_Default___) CheckPortalOperation(portals _dafny.Sequence, alias _dafny.Sequence, role _dafny.Sequence, op _dafny.Sequence) bool {
	var r bool = false
	_ = r
	var _0_last m_ToolOfferModel.OptPortal
	_ = _0_last
	_0_last = m_ToolOfferModel.Companion_OptPortal_.Create_NoPortal_()
	var _1_i _dafny.Int
	_ = _1_i
	_1_i = _dafny.Zero
	for (_1_i).Cmp(_dafny.IntOfUint32((portals).Cardinality())) < 0 {
		var _2_portal m_ToolOfferModel.Portal
		_ = _2_portal
		_2_portal = (portals).Select((_1_i).Uint32()).(m_ToolOfferModel.Portal)
		if _dafny.Companion_Sequence_.Equal((_2_portal).Dtor_alias(), alias) {
			_0_last = m_ToolOfferModel.Companion_OptPortal_.Create_SomePortal_(_2_portal)
		}
		_1_i = (_1_i).Plus(_dafny.One)
	}
	var _source0 m_ToolOfferModel.OptPortal = _0_last
	_ = _source0
	{
		{
			if _source0.Is_NoPortal() {
				r = false
				goto Lmatch0
			}
		}
		{
			var _3_portal m_ToolOfferModel.Portal = _source0.Get_().(m_ToolOfferModel.OptPortal_SomePortal).Portal
			_ = _3_portal
			var _4_roleAllowed bool
			_ = _4_roleAllowed
			var _source1 m_ToolOfferModel.OptStringSet = (_3_portal).Dtor_agentsAllowed()
			_ = _source1
			{
				{
					if _source1.Is_NoSet() {
						_4_roleAllowed = true
						goto Lmatch1
					}
				}
				{
					var _5_values _dafny.Set = _source1.Get_().(m_ToolOfferModel.OptStringSet_SomeSet).Values
					_ = _5_values
					_4_roleAllowed = ((_5_values).Contains(_dafny.UnicodeSeqOfUtf8Bytes("*"))) || ((_5_values).Contains(role))
				}
				goto Lmatch1
			}
		Lmatch1:
			var _6_operationPermitted bool
			_ = _6_operationPermitted
			var _source2 m_ToolOfferModel.OptStringSet = (_3_portal).Dtor_operations()
			_ = _source2
			{
				{
					if _source2.Is_NoSet() {
						_6_operationPermitted = ((_dafny.Companion_Sequence_.Equal(op, _dafny.UnicodeSeqOfUtf8Bytes("read"))) || (_dafny.Companion_Sequence_.Equal(op, _dafny.UnicodeSeqOfUtf8Bytes("write")))) || (_dafny.Companion_Sequence_.Equal(op, _dafny.UnicodeSeqOfUtf8Bytes("git")))
						goto Lmatch2
					}
				}
				{
					var _7_values _dafny.Set = _source2.Get_().(m_ToolOfferModel.OptStringSet_SomeSet).Values
					_ = _7_values
					_6_operationPermitted = (_7_values).Contains(op)
				}
				goto Lmatch2
			}
		Lmatch2:
			r = (_4_roleAllowed) && (_6_operationPermitted)
		}
		goto Lmatch0
	}
Lmatch0:
	return r
}
func (_static *CompanionStruct_Default___) ResolveOfferPre(catalog _dafny.Set, access _dafny.Set, skillTools _dafny.Set, ported _dafny.Set) bool {
	return true
}
func (_static *CompanionStruct_Default___) CheckPortalOperationPre(portals _dafny.Sequence, alias _dafny.Sequence, role _dafny.Sequence, op _dafny.Sequence) bool {
	return true
}

// End of class Default__
