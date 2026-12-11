# Where this style and Harper disagree

Over the measurement text, nowhere: every finding Harper makes this style
makes, and it makes no others. This file records how that is measured and
where the two can still part ways on other text.

## 📌 The pin

| | |
|---|---|
| Harper | `v2.7.0`, commit `dc1182c` (`HARPER_REF` in the Makefile) |
| Vale | built from `vale-cli/vale`, branch `v3`: commit `96031a58`, which no release has yet |
| Corpus | `corpus.txt`, 667,584 bytes, built by `cmd/corpusgen` from that checkout |
| Measured on | 2026-12-11, Apple M1, macOS 15.7.9 |

```sh
make measure
```

```
harper findings : 8483
we reproduced   : 8483
we missed       : 0
we invented     : 0

recall    100.0%
precision 100.0%
```

The comparison runs every rule on both sides but spelling: Harper's
`SpellCheck` is not ported, since Vale has `Vale.Spelling`, and Harper runs
without it. Rerunning
against a different Harper changes every number here.

Findings are matched by overlap on the same line, not by rule name. Two tools
rarely agree on the exact span, and demanding the same span would count one
finding as both a miss and a false positive.

`accepted.tsv` is where a finding this style makes on purpose, and Harper does
not, is written down with its reason. It holds none.

## 🔧 How the match is made

A `script` rule does not use Vale's tokens or tagger. `Harper/lib/harper.tengo`
is Harper's lexer, its dictionary lookup and its tagger, written again for
Vale's script engine, and each rule is the expression Harper wrote, as a
pattern over those tokens. Vale's pattern finder does the matching. Over the
corpus the module's tokens and tags are the same as Harper's, token for token.

A paragraph is read once and kept for every rule, and a rule is not run on a
block that has none of the words its expression needs.

The generated phrase rules are plain Vale checks, and are kept because they
agree with Harper as they are.

## 🚧 Where the two can still differ

**Harper reports one finding per span; this style reports one per rule.** When
two of Harper's linters flag overlapping text it keeps one of them. Vale has
no such pass, so one stretch of text can carry two alerts here where Harper
shows one. The text flagged is the same; the count of alerts on it is not.

**Three rules read a noun phrase Harper finds with a neural model.** The
model is not ported. `HowTo` reads every word as outside a noun phrase,
`PronounInflectionBe` reads a pronoun as one, and `MissingTo` goes by part of
speech. All three agree with Harper on the corpus and on the linters' own
tests.

**The dialect is American.** Harper takes a dialect as a setting.
`Regionalisms`, `InOnTheCards`, `TillDate`, `HaveTakeALook` and
`OutOfTheWindow` are ported for its default.

**A removal carries no fix.** Where Harper's suggestion is to delete the
text, the alert has the message and the span and no `Action`.

**`UseTitleCase` runs on headings.** Its span is the heading's text, without
the marker.

**Some of Harper's rules are not ones Harper runs.** Nine of its 823 linters
ship disabled; they are ported in `optional/` and left out of the package.
Three more exist as Rust with passing tests and never join its lint group:
`HopeYoure`, `ItWouldBe` and `TakeSerious`. Harper cannot report them however
it is configured, so they are not ported. `cmd/offcheck` rechecks both lists
on every `make verify`.

**The corpus is Harper's tests, not all of English.** It holds every sentence
Harper's rules are tested against. A rule that agrees there can still differ
on a construction no test covers.
