import AmqpFormal.TraceCheck.Consumer.Check
import AmqpFormal.TraceCheck.Model.Check
import ClockFormal.TraceCheck.FakeClock.Check
import ClockFormal.TraceCheck.Ticker.Check
import ClockFormal.TraceCheck.Timer.Check
import ProcessFormal.TraceCheck.Group.Check
import ProcessFormal.TraceCheck.Leaf.Check
import ProcessFormal.TraceCheck.Process.Check
import ProcessFormal.TraceCheck.Rundown.Check
import ProcessFormal.TraceCheck.Table.Check

def main (args : List String) : IO UInt32 :=
  Formal.ITF.runCLI
    [ClockFormal.TraceCheck.Timer.checker, ClockFormal.TraceCheck.Ticker.checker,
      ClockFormal.TraceCheck.FakeClock.checker, ProcessFormal.TraceCheck.Rundown.checker,
      ProcessFormal.TraceCheck.Leaf.checker, ProcessFormal.TraceCheck.Process.checker,
      ProcessFormal.TraceCheck.Group.checker, ProcessFormal.TraceCheck.Table.checker,
      AmqpFormal.TraceCheck.Model.checker, AmqpFormal.TraceCheck.Consumer.checker]
    args
