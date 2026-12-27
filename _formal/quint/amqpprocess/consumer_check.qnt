module consumerSmall {
  import consumer(MAX_CONC = 2, MAX_DELIVERIES = 3).* from "./consumer"

  action drainProgress = any {
    doWorkerStart,
    doWorkerFinishAck,
    doWorkerFinishCanceled,
    doLoopExitNormal,
    doLoopExitForced,
    doStopFinish,
  }

  temporal livenessAll =
    drainProgress.weakFair(s) implies
      always((not(s.deliveriesOpen) or s.forced) implies eventually(s.stopDone))

  run gracefulDrainAllAckedTest =
    init
      .then(doDeliver)
      .then(doDeliver)
      .then(doWorkerStart)
      .then(doBeginGracefulStop)
      .then(doWorkerStart)
      .then(doWorkerFinishAck)
      .then(doWorkerFinishAck)
      .then(doLoopExitNormal)
      .then(doStopFinish)
      .expect(invAll and obsGracefulDrainAllAcked)

  run unexpectedCloseTest =
    init
      .then(doDeliver)
      .then(doWorkerStart)
      .then(doUnexpectedClose)
      .then(doWorkerFinishAck)
      .then(doLoopExitNormal)
      .then(doStopFinish)
      .expect(invAll and obsUnexpectedCloseErr)

  run forcedCancelTest =
    init
      .then(doDeliver)
      .then(doWorkerStart)
      .then(doBeginForcedStop)
      .then(doWorkerFinishCanceled)
      .then(doLoopExitForced)
      .then(doStopFinish)
      .expect(invAll and obsForcedCancelInFlight)
}
