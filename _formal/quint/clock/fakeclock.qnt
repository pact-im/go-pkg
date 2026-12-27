/// Models a dual-axis synthetic clock where deadlines are evaluated solely on
/// a monotonic axis while delivered timestamps reflect wall time, ensuring wall
/// clock jumps never disturb timer expiry or periodic ticker phase.
module fakeclock {
  const ITEMS: Set[int]

  type ItemKind =
    | KindTimer
    | KindTicker

  type ChanVal =
    | ChEmpty
    | ChFull(int)

  type Item = {
    kind: ItemKind,
    active: bool,
    whenMono: int,
    originMono: int,
    period: int,
    ch: ChanVal,
  }

  type State = {
    mono: int,
    wall: int,
    items: int -> Item,
  }

  var s: State

  // Jumps directly past any missed ticks while keeping phase aligned to originMono.
  pure def nextTickerWhen(whenM: int, period: int, nowM: int): int =
    whenM + period * (1 + (nowM - whenM) / period)

  pure def fireDue(items: int -> Item, newMono: int, newWall: int): int -> Item =
    ITEMS.mapBy(id => {
      val it = items.get(id)
      if (it.active and it.whenMono <= newMono) {
        val nextCh = if (it.ch == ChEmpty) ChFull(newWall) else it.ch
        if (it.kind == KindTimer) {
          { ...it, active: false, ch: nextCh }
        } else {
          {
            ...it,
            active: true,
            whenMono: nextTickerWhen(it.whenMono, it.period, newMono),
            ch: nextCh,
          }
        }
      } else {
        it
      }
    })

  action init = {
    s' = {
      mono: 0,
      wall: 100,
      items: Map(
        1 -> {
          kind: KindTimer,
          active: false,
          whenMono: 0,
          originMono: 0,
          period: 0,
          ch: ChEmpty,
        },
        2 -> {
          kind: KindTicker,
          active: false,
          whenMono: 0,
          originMono: 0,
          period: 0,
          ch: ChEmpty,
        }
      ),
    }
  }

  action timerReset(d: int): bool = {
    val t = s.items.get(1)
    // Non-positive durations deliver immediately at current wall time without arming.
    val nextT =
      if (d <= 0) {
        { ...t, active: false, whenMono: s.mono, ch: ChFull(s.wall) }
      } else {
        { ...t, active: true, whenMono: s.mono + d, ch: ChEmpty }
      }
    s' = { ...s, items: s.items.set(1, nextT) }
  }

  action timerStop: bool = {
    val t = s.items.get(1)
    s' = { ...s, items: s.items.set(1, { ...t, active: false, ch: ChEmpty }) }
  }

  action tickerReset(d: int): bool = all {
    d > 0,
    val t = s.items.get(2)
    val nextT = {
      ...t,
      active: true,
      whenMono: s.mono + d,
      originMono: s.mono,
      period: d,
      ch: ChEmpty,
    }
    s' = { ...s, items: s.items.set(2, nextT) },
  }

  action tickerStop: bool = {
    val t = s.items.get(2)
    s' = { ...s, items: s.items.set(2, { ...t, active: false, ch: ChEmpty }) }
  }

  action recv(id: int): bool = all {
    id.in(ITEMS),
    s.items.get(id).ch != ChEmpty,
    s' = { ...s, items: s.items.set(id, { ...s.items.get(id), ch: ChEmpty }) },
  }

  action advance(d: int): bool = all {
    d >= 0,
    val newMono = s.mono + d
    val newWall = s.wall + d
    s' = {
      mono: newMono,
      wall: newWall,
      items: fireDue(s.items, newMono, newWall),
    },
  }

  action nextEvent: bool = {
    val activeIds = ITEMS.filter(id => s.items.get(id).active)
    all {
      activeIds.size() > 0,
      val newMono = activeIds.fold(1000000, (acc, id) =>
        if (s.items.get(id).whenMono < acc) s.items.get(id).whenMono else acc
      )
      val newWall = s.wall + (newMono - s.mono)
      s' = {
        mono: newMono,
        wall: newWall,
        items: fireDue(s.items, newMono, newWall),
      },
    }
  }

  action setWall(w: int): bool = {
    s' = { ...s, wall: w }
  }

  action addWall(dw: int): bool = {
    s' = { ...s, wall: s.wall + dw }
  }

  action step = any {
    nondet d = Set(-1, 0, 1, 3).oneOf()
    timerReset(d),
    timerStop,
    nondet p = Set(2, 3).oneOf()
    tickerReset(p),
    tickerStop,
    nondet id = ITEMS.oneOf()
    recv(id),
    nondet adv = Set(0, 1, 4).oneOf()
    advance(adv),
    nextEvent,
    nondet w = Set(0, 50).oneOf()
    setWall(w),
    nondet dw = Set(-50, 50).oneOf()
    all {
      s.wall + dw >= 0,
      s.wall + dw <= 100,
      addWall(dw),
    },
  }

  invariant invNoOverdueActive = ITEMS.forall(id =>
    s.items.get(id).active implies (s.items.get(id).whenMono > s.mono)
  )

  invariant invMonoNonNeg =
    s.mono >= 0

  invariant invTimerExclusive =
    s.items.get(1).active implies (s.items.get(1).ch == ChEmpty)

  invariant invStoppedTickerEmpty =
    not(s.items.get(2).active) implies (s.items.get(2).ch == ChEmpty)

  invariant invTickerPhaseAligned = {
    val tk = s.items.get(2)
    tk.active implies (
      tk.period > 0 and
      tk.whenMono > s.mono and
      (tk.whenMono - tk.originMono) % tk.period == 0
    )
  }

  observation obsWallJumpWithActiveTimer =
    s.items.get(1).active and s.wall < s.mono

  observation obsTickerDelivered =
    s.items.get(2).active and s.items.get(2).ch != ChEmpty

  observation obsTimerImmediate =
    not(s.items.get(1).active) and s.items.get(1).ch != ChEmpty

  val invAll: bool = all {
    invNoOverdueActive,
    invMonoNonNeg,
    invTimerExclusive,
    invStoppedTickerEmpty,
    invTickerPhaseAligned,
  }
}
