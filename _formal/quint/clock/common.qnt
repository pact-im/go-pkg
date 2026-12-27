/// Shared event-lifecycle and caller-thread state for the timer and ticker
/// scheduler protocols, where `Schedule` and `Stop` run outside the lock.
module clockCommon {
  import common.* from "../common"

  type EventId = int
  type Gen = int

  type OptEid =
    | NoEid
    | SomeEid(EventId)

  type EventState =
    | EvActive
    | EvStopped
    | EvFired

  type ThreadOp =
    | Idle
    | ResetCancelOld({ gen: Gen, oldE: EventId })
    | ResetSchedule({ gen: Gen })
    | ResetInstall({ gen: Gen, eid: EventId })
    | ResetCancelNew({ eid: EventId })
    | StopCancelOld({ oldE: EventId })

  // Stopping an already-fired event is a no-op; its callback may still race.
  pure def stopEventState(st: EventState): EventState =
    if (st == EvActive) EvStopped else st
}
