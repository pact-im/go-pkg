module amqpSmall {
  import amqpTypes.* from "./amqp_types"
  import amqp(CHANS = Set(1, 2), MAX_GEN = 2, MAX_LEASES = 1, MAX_WAITERS = 1).* from "./amqp"

  temporal livenessAll =
    all {
      doConnFinishClose.weakFair(s),
      doLeaseRelease(1).weakFair(s),
      doLeaseRelease(2).weakFair(s),
      doChanFinishGracefulStop(1).weakFair(s),
      doChanFinishGracefulStop(2).weakFair(s),
    } implies all {
      always((s.connPhase == CClosing) implies eventually(s.connPhase == CIdle)),
      always(
        (s.chans.get(1).phase == ChDraining) implies eventually(s.chans.get(1).phase == ChIdle)
      ),
      always(
        (s.chans.get(2).phase == ChDraining) implies eventually(s.chans.get(2).phase == ChIdle)
      ),
    }

  run channelDropReusesConnTest =
    init
      .then(doConnStart)
      .then(doConnDialOk)
      .then(doChanStart(1))
      .then(doChanStart(2))
      .then(doChanAcquireEpoch(1))
      .then(doChanAcquireEpoch(2))
      .then(doChanOpenOk(1))
      .then(doChanOpenOk(2))
      .then(doChanDrop(1))
      .then(doChanBeginUnwind(1))
      .then(doChanFinishUnwind(1))
      .then(doChanOpenOk(1))
      .expect(invAll and obsChannelDropReusesConn)

  run connDropRaceAndReconnectTest =
    init
      .then(doConnStart)
      .then(doConnDialOk)
      .then(doChanStart(1))
      .then(doChanStart(2))
      .then(doChanAcquireEpoch(1))
      .then(doChanAcquireEpoch(2))
      .then(doChanOpenOk(1))
      .then(doChanOpenOk(2))
      .then(doConnDrop)
      .then(doChanBeginUnwind(1))
      .then(doChanFinishUnwind(1))
      .then(doConnHandleNotifyClose)
      .then(doChanBeginUnwind(2))
      .then(doChanFinishUnwind(2))
      .then(doConnDialOk)
      .then(doChanAcquireEpoch(1))
      .then(doChanAcquireEpoch(2))
      .then(doChanOpenOk(1))
      .then(doChanOpenOk(2))
      .expect(invAll and obsConnDropRaceAndReconnect)

  run gracefulDrainThenCloseTest =
    init
      .then(doConnStart)
      .then(doConnDialOk)
      .then(doChanStart(1))
      .then(doChanAcquireEpoch(1))
      .then(doChanOpenOk(1))
      .then(doLeaseAcquire(1))
      .then(doChanBeginGracefulStop(1))
      .then(doLeaseRelease(1))
      .then(doChanFinishGracefulStop(1))
      .then(doConnBeginClose)
      .then(doConnFinishClose)
      .expect(invAll and obsGracefulDrainThenClose)

  run waiterZeroTOCTOUTest =
    init
      .then(doConnStart)
      .then(doChanStart(1))
      .then(doWaiterStart(1))
      .then(doConnDialOk)
      .then(doChanAcquireEpoch(1))
      .then(doChanOpenOk(1))
      .then(doWaiterAcquire(1))
      .expect(invAll and obsWaiterZeroTOCTOU)
}
