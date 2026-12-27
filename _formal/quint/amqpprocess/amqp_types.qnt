/// Epoch and channel-lifecycle state types for the AMQP connection/channel
/// recovery protocol, separating published connection epochs from immediate
/// transport drops (`connAlive` flips before `NotifyClose` clears `curGen`).
module amqpTypes {
  type ConnPhase =
    | CIdle
    | CRunning
    | CClosing

  type ChanPhase =
    | ChIdle
    | ChWaitingEpoch
    | ChOpening
    | ChActive
    | ChUnwinding
    | ChDraining

  type ChanState = {
    phase: ChanPhase,
    epGen: int,
    afterGen: int,
    chAlive: bool,
    leases: int,
    waiters: int,
    // Ghost history flags used solely by reachability observations.
    reusedLiveConn: bool,
    racedConnDrop: bool,
    drainedLease: bool,
    wokeWaiter: bool,
  }

  type SystemState = {
    connPhase: ConnPhase,
    nextGen: int,
    // 0 indicates no published connection epoch.
    curGen: int,
    // Flips false on TCP drop immediately, before NotifyClose clears curGen.
    connAlive: bool,
    chans: int -> ChanState,
  }
}
