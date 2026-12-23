/// Shared identifier types and error-precedence helper for `process` formal models.
module common {
  type ThreadId = int

  pure def firstNon(none: e, a: e, b: e, c: e): e =
    if (a != none) a else if (b != none) b else c
}
