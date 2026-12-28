/// Models bounded-concurrency AMQP message consumption and shutdown: graceful
/// stop cancels delivery admission while preserving worker contexts so all
/// buffered and in-flight messages finish acknowledging, whereas forced stop
/// cancels `runCtx` immediately even while deliveries remain open.
module consumer {
  const MAX_CONC: int
  const MAX_DELIVERIES: int

  type ConsumerResult =
    | ResNone
    | ResNil
    | ResConsumerClosed
    | ResCanceled

  type ConsumerState = {
    deliveriesOpen: bool,
    queued: int,
    deliveredTotal: int,
    inFlight: int,
    acked: int,
    canceled: bool,
    forced: bool,
    runCtxCanceled: bool,
    loopDone: bool,
    cbDone: bool,
    stopDone: bool,
    resultErr: ConsumerResult,
  }

  var s: ConsumerState

  action init = {
    s' = {
      deliveriesOpen: true,
      queued: 0,
      deliveredTotal: 0,
      inFlight: 0,
      acked: 0,
      canceled: false,
      forced: false,
      runCtxCanceled: false,
      loopDone: false,
      cbDone: false,
      stopDone: false,
      resultErr: ResNone,
    }
  }

  action doDeliver = all {
    s.deliveriesOpen,
    s.deliveredTotal < MAX_DELIVERIES,
    not(s.loopDone),
    s' = { ...s, queued: s.queued + 1, deliveredTotal: s.deliveredTotal + 1 },
  }

  action doWorkerStart = all {
    s.queued > 0,
    s.inFlight < MAX_CONC,
    not(s.runCtxCanceled),
    not(s.loopDone),
    s' = { ...s, queued: s.queued - 1, inFlight: s.inFlight + 1 },
  }

  action doWorkerFinishAck = all {
    s.inFlight > 0,
    not(s.runCtxCanceled),
    s' = { ...s, inFlight: s.inFlight - 1, acked: s.acked + 1 },
  }

  action doWorkerFinishCanceled = all {
    s.inFlight > 0,
    s.runCtxCanceled,
    s' = { ...s, inFlight: s.inFlight - 1 },
  }

  action doUnexpectedClose = all {
    s.deliveriesOpen,
    not(s.cbDone),
    s' = { ...s, deliveriesOpen: false },
  }

  action doBeginGracefulStop = all {
    not(s.cbDone),
    not(s.loopDone),
    not(s.forced),
    s.deliveriesOpen or s.queued > 0 or s.inFlight > 0,
    s' = { ...s, cbDone: true, canceled: true, deliveriesOpen: false },
  }

  // Forced shutdown cancels runCtx immediately even if the deliveries
  // channel remains open (e.g. runCtx canceled before Cancel or connection
  // aborted via CloseDeadline).
  action doBeginForcedStop = all {
    not(s.forced),
    not(s.loopDone),
    not(s.stopDone),
    s.deliveriesOpen or s.queued > 0 or s.inFlight > 0,
    s' = { ...s, cbDone: true, forced: true, runCtxCanceled: true },
  }

  action doLoopExitNormal = all {
    not(s.loopDone),
    not(s.deliveriesOpen),
    s.queued == 0,
    s.inFlight == 0,
    not(s.runCtxCanceled),
    val res = if (s.canceled) ResNil else ResConsumerClosed
    s' = { ...s, loopDone: true, resultErr: res },
  }

  action doLoopExitForced = all {
    not(s.loopDone),
    s.runCtxCanceled,
    s.inFlight == 0,
    s' = { ...s, loopDone: true, resultErr: ResCanceled },
  }

  action doStopFinish = all {
    not(s.stopDone),
    s.loopDone,
    s' = { ...s, cbDone: true, stopDone: true },
  }

  action step = any {
    doDeliver,
    doWorkerStart,
    doWorkerFinishAck,
    doWorkerFinishCanceled,
    doUnexpectedClose,
    doBeginGracefulStop,
    doBeginForcedStop,
    doLoopExitNormal,
    doLoopExitForced,
    doStopFinish,
  }

  invariant invConcurrencyBounds =
    s.inFlight >= 0 and s.inFlight <= MAX_CONC

  invariant invQueueAndAckBounds =
    s.queued >= 0 and s.acked >= 0 and s.acked <= s.deliveredTotal

  invariant invNoInFlightWhenLoopDone =
    s.loopDone implies (s.inFlight == 0)

  invariant invGracefulPreservesRunCtx =
    (s.canceled and not(s.forced)) implies not(s.runCtxCanceled)

  invariant invGracefulDrainsAll =
    (s.loopDone and s.canceled and not(s.forced)) implies all {
      s.queued == 0,
      s.acked == s.deliveredTotal,
      s.resultErr == ResNil,
    }

  invariant invUnexpectedCloseError =
    (s.loopDone and not(s.canceled) and not(s.forced)) implies
      (s.resultErr == ResConsumerClosed)

  invariant invForcedCancelError =
    (s.loopDone and s.forced) implies (s.resultErr == ResCanceled)

  observation obsGracefulDrainAllAcked = all {
    s.stopDone,
    s.canceled,
    not(s.forced),
    s.deliveredTotal >= 2,
    s.acked == s.deliveredTotal,
    s.resultErr == ResNil,
  }

  observation obsUnexpectedCloseErr = all {
    s.stopDone,
    not(s.canceled),
    not(s.forced),
    s.resultErr == ResConsumerClosed,
  }

  observation obsForcedCancelInFlight = all {
    s.stopDone,
    s.forced,
    s.deliveredTotal >= 1,
    s.acked < s.deliveredTotal,
    s.resultErr == ResCanceled,
  }

  observation obsForcedAbortDeliveriesOpen = all {
    s.stopDone,
    s.forced,
    s.deliveriesOpen,
    s.resultErr == ResCanceled,
  }

  val invAll: bool = all {
    invConcurrencyBounds,
    invQueueAndAckBounds,
    invNoInFlightWhenLoopDone,
    invGracefulPreservesRunCtx,
    invGracefulDrainsAll,
    invUnexpectedCloseError,
    invForcedCancelError,
  }
}
