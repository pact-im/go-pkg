/// Shared lifecycle and caller thread types for the `clock` formal models.
module common {
  type EventId = int
  type Gen = int
  type ThreadId = int

  type OptEid = NoEid | SomeEid(EventId)
  type EventState = EvActive | EvStopped | EvFired

  type ThreadOp =
    | Idle
    | ResetCancelOld({ gen: Gen, oldE: EventId })
    | ResetSchedule({ gen: Gen })
    | ResetInstall({ gen: Gen, eid: EventId })
    | ResetCancelNew({ eid: EventId })
    | StopCancelOld({ oldE: EventId })

  pure def stopEventState(st: EventState): EventState =
    if (st == EvActive) EvStopped else st
}
