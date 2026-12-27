/// Minimal polymorphic primitives shared across the Quint specifications so
/// error precedence and map updates share one exact definition.
module common {
  type ThreadId = int

  pure def firstNon(none: e, a: e, b: e, c: e): e =
    if (a != none) a else if (b != none) b else c

  pure def mapRemove(m: k -> v, key: k): k -> v =
    m.keys().exclude(Set(key)).mapBy(k2 => m.get(k2))

  pure def mapUpdate(m: k -> v, key: k, f: (v) => v): k -> v =
    m.set(key, f(m.get(key)))
}
