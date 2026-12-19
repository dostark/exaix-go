module LifecycleModel {
  datatype RunState =
    | Queued
    | Planning
    | AwaitingPlanApproval
    | Executing
    | Verifying
    | AwaitingIntegrationApproval
    | Integrating
    | Integrated
    | Parked
    | Escalated
    | Failed
    | Cancelled
    | Completed

  datatype OptState = Absent | Present(state: RunState)

  datatype Event =
    | StateChanged(runId: string, state: OptState)
    | Unrelated

  datatype FoldResult =
    | FoldOk(state: RunState)
    | FoldInvalidState(runId: string)
    | FoldIllegalMove(from: RunState, to: RunState)

  ghost predicate Init(s: RunState) {
    s == Queued
  }

  ghost predicate Terminal(s: RunState) {
    s == Integrated || s == Escalated || s == Failed || s == Cancelled || s == Completed
  }

  ghost predicate Legal(from: RunState, to: RunState) {
    match from
    case Queued => to == Planning
    case Planning => to == AwaitingPlanApproval || to == Parked || to == Failed || to == Completed
    case AwaitingPlanApproval => to == Executing || to == Cancelled || to == Planning || to == Completed
    case Executing => to == Verifying || to == Parked || to == Failed
    case Verifying => to == Executing || to == AwaitingIntegrationApproval || to == Parked
    case AwaitingIntegrationApproval => to == Integrating || to == Executing
    case Integrating => to == Integrated || to == Executing
    case Parked => to == Executing || to == Cancelled || to == Planning || to == Escalated
    case Integrated => false
    case Escalated => false
    case Failed => false
    case Cancelled => false
    case Completed => false
  }

  ghost predicate Next(s: RunState, t: RunState) {
    Legal(s, t)
  }

  ghost function ApplyEvent(current: RunState, targetRunId: string, ev: Event): FoldResult {
    match ev
    case Unrelated => FoldOk(current)
    case StateChanged(runId, state) =>
      if runId != targetRunId then
        FoldOk(current)
      else
        match state
        case Absent => FoldInvalidState(runId)
        case Present(next) =>
          if Legal(current, next) then
            FoldOk(next)
          else
            FoldIllegalMove(current, next)
  }

  ghost function FoldFrom(targetRunId: string, current: RunState, events: seq<Event>): FoldResult
    decreases |events|
  {
    if |events| == 0 then
      FoldOk(current)
    else
      match ApplyEvent(current, targetRunId, events[0])
      case FoldOk(next) => FoldFrom(targetRunId, next, events[1..])
      case FoldInvalidState(runId) => FoldInvalidState(runId)
      case FoldIllegalMove(from, to) => FoldIllegalMove(from, to)
  }

  ghost function FoldSpec(targetRunId: string, events: seq<Event>): FoldResult {
    FoldFrom(targetRunId, Queued, events)
  }

  ghost predicate AcceptedTrace(
    targetRunId: string,
    current: RunState,
    events: seq<Event>,
    end: RunState
  )
    decreases |events|
  {
    if |events| == 0 then
      current == end
    else
      exists next :: ApplyEvent(current, targetRunId, events[0]) == FoldOk(next) &&
        AcceptedTrace(targetRunId, next, events[1..], end)
  }

  lemma InitIsQueued(s: RunState)
    requires Init(s)
    ensures s == Queued
  {
  }

  lemma LegalMoveAccepted(current: RunState, targetRunId: string, to: RunState)
    requires Legal(current, to)
    ensures ApplyEvent(current, targetRunId, StateChanged(targetRunId, Present(to))) == FoldOk(to)
  {
  }

  lemma IllegalMoveRejected(current: RunState, targetRunId: string, to: RunState)
    requires !Legal(current, to)
    ensures ApplyEvent(current, targetRunId, StateChanged(targetRunId, Present(to))) == FoldIllegalMove(current, to)
  {
  }

  lemma MissingStateRejected(current: RunState, targetRunId: string)
    ensures ApplyEvent(current, targetRunId, StateChanged(targetRunId, Absent)) == FoldInvalidState(targetRunId)
  {
  }

  lemma OtherRunIgnored(current: RunState, targetRunId: string, otherRunId: string, state: OptState)
    requires otherRunId != targetRunId
    ensures ApplyEvent(current, targetRunId, StateChanged(otherRunId, state)) == FoldOk(current)
  {
  }

  lemma UnrelatedIgnored(current: RunState, targetRunId: string)
    ensures ApplyEvent(current, targetRunId, Unrelated) == FoldOk(current)
  {
  }

  lemma TerminalNoMove(s: RunState, t: RunState)
    requires Terminal(s)
    ensures !Legal(s, t)
  {
    match s
    case Queued =>
    case Planning =>
    case AwaitingPlanApproval =>
    case Executing =>
    case Verifying =>
    case AwaitingIntegrationApproval =>
    case Integrating =>
    case Integrated =>
    case Parked =>
    case Escalated =>
    case Failed =>
    case Cancelled =>
    case Completed =>
  }

  lemma NextIsTableMove(s: RunState, t: RunState)
    requires Next(s, t)
    ensures Legal(s, t)
  {
  }

  lemma ApplyEventSuccessIsLegalOrIgnored(
    current: RunState,
    targetRunId: string,
    ev: Event,
    next: RunState
  )
    requires ApplyEvent(current, targetRunId, ev) == FoldOk(next)
    ensures next == current || Legal(current, next)
  {
    match ev
    case Unrelated =>
    case StateChanged(runId, state) =>
      if runId != targetRunId {
      } else {
        match state
        case Absent =>
        case Present(target) =>
          if Legal(current, target) {
          } else {
          }
      }
  }

  lemma FoldFromAcceptedIsAcceptedTrace(
    targetRunId: string,
    current: RunState,
    events: seq<Event>,
    end: RunState
  )
    requires FoldFrom(targetRunId, current, events) == FoldOk(end)
    ensures AcceptedTrace(targetRunId, current, events, end)
    decreases |events|
  {
    if |events| > 0 {
      assert ApplyEvent(current, targetRunId, events[0]).FoldOk?;
      var next := ApplyEvent(current, targetRunId, events[0]).state;
      assert ApplyEvent(current, targetRunId, events[0]) == FoldOk(next);
      FoldFromAcceptedIsAcceptedTrace(targetRunId, next, events[1..], end);
      assert AcceptedTrace(targetRunId, current, events, end);
    }
  }

  lemma FailedFirstEventStopsFold(
    targetRunId: string,
    current: RunState,
    first: Event,
    rest: seq<Event>,
    errRunId: string
  )
    requires ApplyEvent(current, targetRunId, first) == FoldInvalidState(errRunId)
    ensures FoldFrom(targetRunId, current, [first] + rest) == FoldInvalidState(errRunId)
  {
  }

  lemma IllegalFirstEventStopsFold(
    targetRunId: string,
    current: RunState,
    first: Event,
    rest: seq<Event>,
    from: RunState,
    to: RunState
  )
    requires ApplyEvent(current, targetRunId, first) == FoldIllegalMove(from, to)
    ensures FoldFrom(targetRunId, current, [first] + rest) == FoldIllegalMove(from, to)
  {
  }

  lemma ApplyEventTerminalKeepsStateOrFails(
    targetRunId: string,
    current: RunState,
    ev: Event,
    next: RunState
  )
    requires Terminal(current)
    requires ApplyEvent(current, targetRunId, ev) == FoldOk(next)
    ensures next == current
  {
    match ev
    case Unrelated =>
    case StateChanged(runId, state) =>
      if runId != targetRunId {
      } else {
        match state
        case Absent =>
        case Present(target) =>
          TerminalNoMove(current, target);
      }
  }

  lemma FoldFromTerminalStays(
    targetRunId: string,
    current: RunState,
    events: seq<Event>
  )
    requires Terminal(current)
    ensures match FoldFrom(targetRunId, current, events)
      case FoldOk(state) => state == current
      case FoldInvalidState(_) => true
      case FoldIllegalMove(_, _) => true
    decreases |events|
  {
    if |events| > 0 {
      var step := ApplyEvent(current, targetRunId, events[0]);
      match step
      case FoldOk(next) =>
        ApplyEventTerminalKeepsStateOrFails(targetRunId, current, events[0], next);
        FoldFromTerminalStays(targetRunId, next, events[1..]);
      case FoldInvalidState(_) =>
      case FoldIllegalMove(_, _) =>
    }
  }

  lemma CriterionWitness()
    ensures Init(Queued)
    ensures Next(Queued, Planning)
    ensures !Next(Integrated, Executing)
    ensures FoldSpec("run-1", [StateChanged("run-1", Present(Planning)), StateChanged("run-1", Present(AwaitingPlanApproval))]) == FoldOk(AwaitingPlanApproval)
    ensures FoldSpec("run-1", [StateChanged("run-1", Present(Planning)), StateChanged("run-1", Present(Executing))]) == FoldIllegalMove(Planning, Executing)
    ensures FoldSpec("run-1", [StateChanged("other", Present(Executing))]) == FoldOk(Queued)
  {
  }
}
