/// Models AMQP connection epoch publication, independent per-channel recovery,
/// zero-TOCTOU acquire waiters, and lease draining via `rundownCore`.
/// Abstracts broker frames to liveness flags (`connAlive`, `chAlive`) so
/// channel-drop isolation, stale-epoch races, and shutdown draining are
/// exhaustively checked without network I/O.
module amqp {
  import common.* from "../common"
  import rundownCore.* from "../process/rundown"
  import amqpTypes.* from "./amqp_types"

  const CHANS: Set[int]
  const MAX_GEN: int
  const MAX_LEASES: int
  const MAX_WAITERS: int

  var s: SystemState

  pure def initChan: ChanState = {
    phase: ChIdle,
    epGen: 0,
    afterGen: 0,
    chAlive: false,
    leases: 0,
    waiters: 0,
    reusedLiveConn: false,
    racedConnDrop: false,
    drainedLease: false,
    wokeWaiter: false,
  }

  pure def chanRundown(c: ChanState): Rundown = {
    closed: c.phase == ChUnwinding or c.phase == ChDraining,
    refs: c.leases,
  }

  pure def updateChan(st: SystemState, id: int, f: (ChanState) => ChanState): SystemState =
    { ...st, chans: mapUpdate(st.chans, id, f) }

  action init = {
    s' = {
      connPhase: CIdle,
      nextGen: 0,
      curGen: 0,
      connAlive: false,
      chans: CHANS.mapBy(_ => initChan),
    }
  }

  action doConnStart = all {
    s.connPhase == CIdle,
    s' = { ...s, connPhase: CRunning },
  }

  action doConnDialOk = all {
    s.connPhase == CRunning,
    s.curGen == 0,
    s.nextGen < MAX_GEN,
    val g = s.nextGen + 1
    s' = { ...s, nextGen: g, curGen: g, connAlive: true },
  }

  // Models TCP drop / broker close: connAlive becomes false immediately and all
  // channels on curGen close (AMQP 0-9-1 cascade), while curGen stays published
  // until the connection monitor handles NotifyClose.
  action doConnDrop = all {
    s.connPhase == CRunning,
    s.curGen > 0,
    s.connAlive,
    s' = {
      ...s,
      connAlive: false,
      chans: CHANS.mapBy(id =>
        val c = s.chans.get(id)
        if (c.epGen == s.curGen) { ...c, chAlive: false } else c
      ),
    },
  }

  action doConnHandleNotifyClose = all {
    s.connPhase == CRunning,
    s.curGen > 0,
    not(s.connAlive),
    s' = { ...s, curGen: 0 },
  }

  action doConnBeginClose = all {
    s.connPhase == CRunning,
    CHANS.forall(id => s.chans.get(id).phase == ChIdle),
    s' = { ...s, connPhase: CClosing, curGen: 0, connAlive: false },
  }

  action doConnFinishClose = all {
    s.connPhase == CClosing,
    s' = { ...s, connPhase: CIdle },
  }

  action doChanStart(id: int): bool = all {
    s.connPhase == CRunning,
    s.chans.get(id).phase == ChIdle,
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChWaitingEpoch,
      epGen: 0,
      afterGen: 0,
      chAlive: false,
    }),
  }

  // Comparing against afterGen guarantees a channel never re-enters an epoch
  // it already observed as dead, even before NotifyClose clears curGen.
  action doChanAcquireEpoch(id: int): bool = all {
    s.connPhase == CRunning,
    s.chans.get(id).phase == ChWaitingEpoch,
    s.curGen > s.chans.get(id).afterGen,
    s.connAlive,
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChOpening,
      epGen: s.curGen,
      afterGen: s.curGen,
    }),
  }

  action doChanOpenOk(id: int): bool = all {
    s.chans.get(id).phase == ChOpening,
    s.connAlive,
    s.curGen == s.chans.get(id).epGen,
    s' = updateChan(s, id, c => { ...c, phase: ChActive, chAlive: true }),
  }

  action doChanOpenFailConnAlive(id: int): bool = all {
    s.chans.get(id).phase == ChOpening,
    s.connAlive,
    s.curGen == s.chans.get(id).epGen,
    s' = updateChan(s, id, c => { ...c, phase: ChOpening, reusedLiveConn: true }),
  }

  action doChanOpenFailConnDead(id: int): bool = all {
    s.chans.get(id).phase == ChOpening,
    not(s.connAlive and s.curGen == s.chans.get(id).epGen),
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChWaitingEpoch,
      epGen: 0,
      racedConnDrop: c.racedConnDrop or (s.curGen == c.epGen),
    }),
  }

  action doChanDrop(id: int): bool = all {
    s.chans.get(id).phase == ChActive,
    s.chans.get(id).chAlive,
    s' = updateChan(s, id, c => { ...c, chAlive: false }),
  }

  action doChanBeginUnwind(id: int): bool = all {
    s.chans.get(id).phase == ChActive,
    not(s.chans.get(id).chAlive and s.connAlive and s.curGen == s.chans.get(id).epGen),
    s' = updateChan(s, id, c => { ...c, phase: ChUnwinding }),
  }

  action doChanFinishUnwind(id: int): bool = all {
    s.chans.get(id).phase == ChUnwinding,
    rundownDrained(chanRundown(s.chans.get(id))),
    s' = updateChan(s, id, c =>
      val connStillLive = s.connAlive and s.curGen == c.epGen and c.epGen > 0
      if (connStillLive) {
        { ...c, phase: ChOpening, chAlive: false, reusedLiveConn: true }
      } else {
        val raced = s.curGen == c.epGen and c.epGen > 0
        {
          ...c,
          phase: ChWaitingEpoch,
          epGen: 0,
          chAlive: false,
          racedConnDrop: c.racedConnDrop or raced,
        }
      }
    ),
  }

  action doLeaseAcquire(id: int): bool = all {
    s.chans.get(id).phase == ChActive,
    s.chans.get(id).chAlive,
    rundownCanAcquire(chanRundown(s.chans.get(id))),
    s.chans.get(id).leases < MAX_LEASES,
    s' = updateChan(s, id, c => { ...c, leases: rundownAcquire(chanRundown(c)).refs }),
  }

  action doLeaseRelease(id: int): bool = all {
    s.chans.get(id).leases > 0,
    val ph = s.chans.get(id).phase
    ph == ChActive or ph == ChUnwinding or ph == ChDraining,
    s' = updateChan(s, id, c => { ...c, leases: rundownRelease(chanRundown(c)).refs }),
  }

  action doWaiterStart(id: int): bool = all {
    val ph = s.chans.get(id).phase
    ph == ChWaitingEpoch or ph == ChOpening or ph == ChUnwinding,
    s.chans.get(id).waiters < MAX_WAITERS,
    s' = updateChan(s, id, c => { ...c, waiters: c.waiters + 1 }),
  }

  action doWaiterCancel(id: int): bool = all {
    s.chans.get(id).waiters > 0,
    s' = updateChan(s, id, c => { ...c, waiters: c.waiters - 1 }),
  }

  action doWaiterAcquire(id: int): bool = all {
    s.chans.get(id).phase == ChActive,
    s.chans.get(id).chAlive,
    s.chans.get(id).waiters > 0,
    s.chans.get(id).leases < MAX_LEASES,
    s' = updateChan(s, id, c => {
      ...c,
      waiters: c.waiters - 1,
      leases: rundownAcquire(chanRundown(c)).refs,
      wokeWaiter: true,
    }),
  }

  action doChanBeginGracefulStop(id: int): bool = all {
    s.chans.get(id).phase == ChActive,
    s.chans.get(id).chAlive,
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChDraining,
      waiters: 0,
      drainedLease: c.drainedLease or (c.leases > 0),
    }),
  }

  action doChanFinishGracefulStop(id: int): bool = all {
    s.chans.get(id).phase == ChDraining,
    rundownDrained(chanRundown(s.chans.get(id))),
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChIdle,
      epGen: 0,
      afterGen: 0,
      chAlive: false,
      waiters: 0,
    }),
  }

  action doChanStopWhileWaiting(id: int): bool = all {
    s.chans.get(id).phase == ChWaitingEpoch,
    s' = updateChan(s, id, c => {
      ...c,
      phase: ChIdle,
      epGen: 0,
      afterGen: 0,
      chAlive: false,
      waiters: 0,
    }),
  }

  action step = any {
    doConnStart,
    doConnDialOk,
    doConnDrop,
    doConnHandleNotifyClose,
    doConnBeginClose,
    doConnFinishClose,
    nondet id = CHANS.oneOf()
    any {
      doChanStart(id),
      doChanAcquireEpoch(id),
      doChanOpenOk(id),
      doChanOpenFailConnAlive(id),
      doChanOpenFailConnDead(id),
      doChanDrop(id),
      doChanBeginUnwind(id),
      doChanFinishUnwind(id),
      doLeaseAcquire(id),
      doLeaseRelease(id),
      doWaiterStart(id),
      doWaiterCancel(id),
      doWaiterAcquire(id),
      doChanBeginGracefulStop(id),
      doChanFinishGracefulStop(id),
      doChanStopWhileWaiting(id),
    },
  }

  // Focused step without waiter ping-pong or premature idle shutdown, used to
  // sample deep active/drop/unwind/lease/reconnect interleavings.
  action focusedStep = any {
    doConnStart,
    doConnDialOk,
    doConnDrop,
    doConnHandleNotifyClose,
    nondet id = CHANS.oneOf()
    any {
      doChanStart(id),
      doChanAcquireEpoch(id),
      doChanOpenOk(id),
      doChanDrop(id),
      doChanBeginUnwind(id),
      doChanFinishUnwind(id),
      doLeaseAcquire(id),
      doLeaseRelease(id),
      doChanBeginGracefulStop(id),
      doChanFinishGracefulStop(id),
    },
  }

  invariant invConnGenBounds =
    s.curGen >= 0 and s.curGen <= s.nextGen

  invariant invNotRunningClearsEpoch =
    (s.connPhase != CRunning) implies (s.curGen == 0 and not(s.connAlive))

  invariant invChanBounds =
    CHANS.forall(id =>
      val c = s.chans.get(id)
      all {
        c.epGen >= 0 and c.epGen <= s.nextGen,
        c.afterGen >= 0 and c.afterGen <= s.nextGen,
        c.leases >= 0 and c.leases <= MAX_LEASES,
        c.waiters >= 0 and c.waiters <= MAX_WAITERS,
      }
    )

  invariant invIdleChanClean =
    CHANS.forall(id =>
      val c = s.chans.get(id)
      (c.phase == ChIdle) implies all {
        c.leases == 0,
        c.epGen == 0,
        not(c.chAlive),
        c.waiters == 0,
      }
    )

  invariant invDrainingNoWaiters =
    CHANS.forall(id =>
      (s.chans.get(id).phase == ChDraining) implies (s.chans.get(id).waiters == 0)
    )

  invariant invPreActiveNoLeases =
    CHANS.forall(id =>
      val c = s.chans.get(id)
      (c.phase == ChWaitingEpoch or c.phase == ChOpening) implies (c.leases == 0)
    )

  invariant invLiveActiveMatchesCurGen =
    CHANS.forall(id =>
      val c = s.chans.get(id)
      (c.phase == ChActive and c.chAlive and s.connAlive and s.curGen > 0) implies
        (c.epGen == s.curGen)
    )

  observation obsChannelDropReusesConn = all {
    s.connPhase == CRunning,
    s.curGen == 1,
    s.connAlive,
    s.chans.get(1).phase == ChActive,
    s.chans.get(1).epGen == 1,
    s.chans.get(1).reusedLiveConn,
    s.chans.get(2).phase == ChActive,
    s.chans.get(2).epGen == 1,
  }

  observation obsConnDropRaceAndReconnect = all {
    s.connPhase == CRunning,
    s.curGen == 2,
    s.connAlive,
    s.chans.get(1).phase == ChActive,
    s.chans.get(1).epGen == 2,
    s.chans.get(1).racedConnDrop,
    s.chans.get(2).phase == ChActive,
    s.chans.get(2).epGen == 2,
  }

  observation obsGracefulDrainThenClose = all {
    s.connPhase == CIdle,
    s.nextGen >= 1,
    s.chans.get(1).phase == ChIdle,
    s.chans.get(1).drainedLease,
    not(s.chans.get(1).wokeWaiter),
  }

  observation obsWaiterZeroTOCTOU = all {
    s.chans.get(1).phase == ChActive,
    s.chans.get(1).wokeWaiter,
    s.chans.get(1).leases >= 1,
    s.chans.get(1).waiters == 0,
  }

  observation obsOpenFailConnAlive = all {
    s.chans.get(1).phase == ChOpening,
    s.chans.get(1).reusedLiveConn,
  }

  observation obsOpenFailConnDead = all {
    s.chans.get(1).phase == ChWaitingEpoch,
    s.chans.get(1).racedConnDrop,
  }

  val invAll: bool = all {
    invConnGenBounds,
    invNotRunningClearsEpoch,
    invChanBounds,
    invIdleChanClean,
    invDrainingNoWaiters,
    invPreActiveNoLeases,
    invLiveActiveMatchesCurGen,
  }
}
