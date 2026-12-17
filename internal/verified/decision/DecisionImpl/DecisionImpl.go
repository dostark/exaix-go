// Package DecisionImpl
// Dafny module DecisionImpl compiled into Go

package DecisionImpl

import (
	os "os"

	m__System "github.com/dafny-lang/DafnyRuntimeGo/v4/System_"
	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"
	m_DecisionModel "github.com/dostark/exaix-go/internal/verified/decision/DecisionModel"
)

var _ = os.Args
var _ _dafny.Dummy__
var _ m__System.Dummy__
var _ m_DecisionModel.Dummy__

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
	return "DecisionImpl.Default__"
}
func (_this *Default__) ParentTraits_() []*_dafny.TraitID {
	return [](*_dafny.TraitID){}
}

var _ _dafny.TraitOffspring = &Default__{}

func (_static *CompanionStruct_Default___) Consume(alreadyConsumed bool, decisionId _dafny.Sequence, decisionRun _dafny.Sequence, expectedRun _dafny.Sequence, decisionGate m_DecisionModel.Gate, expectedGate m_DecisionModel.Gate, decisionScope m_DecisionModel.DecisionScope, expectedScope m_DecisionModel.DecisionScope) m_DecisionModel.ConsumeResult {
	var r m_DecisionModel.ConsumeResult = m_DecisionModel.Companion_ConsumeResult_.Default()
	_ = r
	if ((((_dafny.Companion_Sequence_.Equal(decisionId, _dafny.UnicodeSeqOfUtf8Bytes(""))) || (_dafny.Companion_Sequence_.Equal(expectedRun, _dafny.UnicodeSeqOfUtf8Bytes("")))) || (!_dafny.Companion_Sequence_.Equal(decisionRun, expectedRun))) || (!(decisionGate).Equals(expectedGate))) || (!(m_DecisionModel.Companion_Default___.ScopeMatches(expectedGate, decisionScope, expectedScope))) {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_ScopeMismatch_()
	} else if alreadyConsumed {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_AlreadyConsumed_()
	} else {
		r = m_DecisionModel.Companion_ConsumeResult_.Create_ConsumeAllowed_()
	}
	return r
}
func (_static *CompanionStruct_Default___) ConsumePre(alreadyConsumed bool, decisionId _dafny.Sequence, decisionRun _dafny.Sequence, expectedRun _dafny.Sequence, decisionGate m_DecisionModel.Gate, expectedGate m_DecisionModel.Gate, decisionScope m_DecisionModel.DecisionScope, expectedScope m_DecisionModel.DecisionScope) bool {
	return true
}

// End of class Default__
