# Benchmarks

What this style costs to run.

It ships 547 rules, and compiling them is most of what a short run spends:
0.27 s before a byte of input is read, against 0.08 s of work on an 11 KB
document. Both tools this repository involves amortise that across a batch, so
a repository-wide run pays it once rather than per file.

## 📌 The pin

| | |
|---|---|
| Vale | `v3.17.0`, built from source, against `regexp2 v2.5.5` |
| This style | `dist/Harper.zip`, built by `make package` from the tree below |
| Machine | Apple M1, 8 cores, macOS 15.7.4 |
| Measured on | 2026-08-05 |
| Timing | [hyperfine][hyperfine], 1 warmup, 10 runs (5 on inputs over 70 KB) |
| Memory | `/usr/bin/time -l`, peak RSS, one run |

```sh
vale --output=line --no-global --config=bench.ini FILE
```

## 📏 Running the measurements

```sh
make measure        # score against Harper
make verify         # replay every example through Vale and compare
```

`measure` runs both tools over the same text and matches findings by position.
The text is Harper's own examples, extracted by `cmd/corpusgen`: every sentence
its rules are tested against, right and wrong alike. Ordinary prose would not
do, since a grammar rule only does anything on text that is already wrong. It
prints the score, the rules on each side of the gap, and a ledger of what each
one reproduces against what it invents; [DIFFERENCES.md](DIFFERENCES.md) is
where that score is accounted for.

Its timing line is not a speed comparison. It runs all 823 of Harper's linters
on one side and this style's 455 on the other, with a spell checker on one side
only, and reports both so a run that hangs is visible.

`verify` runs each `.weir` example through Vale, applies the fix, and compares
against Harper's own output. It also runs `cmd/offcheck`, which rechecks the
list of linters Harper ships disabled so a release that enables one fails here.

## ⏱️ Time

Five inputs, measured separately, because on anything small the fixed cost is
most of the number:

| input | size | wall | CPU |
|---|---|---|---|
| empty | 0 B | 274.5 ms ± 9.6 | 459 ms |
| `essay.md` | 11.4 KB | 349.3 ms ± 8.8 | 537 ms |
| `bench.md` | 72.6 KB | 686.3 ms ± 29.5 | 879 ms |
| `bench.adoc` | 77.7 KB | 894.0 ms ± 43.4 | 1.06 s |
| `corpus.txt` | 652 KB | 5.320 s ± 0.345 | 13.41 s |

The empty file is the floor: start-up, rule compilation, dictionary build.
Subtracting it leaves the work done on the document itself — 0.075 s for the
essay, 0.41 s for the Markdown document, 5.05 s for the corpus.

CPU exceeds wall clock because rules compile across cores, and on a large block
they match across cores too. On one core the floor is 0.60 s rather than 0.27 s;
the wall-clock figures above assume the cores are free, which on a busy CI
runner they are not.

`corpus.txt` is not prose. It is every sentence Harper's rules are tested
against, one per paragraph, so it is far denser in errors than anything a
person writes, and a plain-text file is a single block to Vale rather than a
document split into paragraphs. It is the input this port is scored on, not a
workload.

`bench.adoc` costs about a third more than `bench.md` for the same text, which
is what Vale's AsciiDoc parsing costs over its Markdown parsing.

## 🧠 Memory

Peak resident set size, one run each:

| input | peak RSS |
|---|---|
| empty | 183 MB |
| `essay.md` | 186 MB |
| `bench.md` | 188 MB |
| `corpus.txt` | 306 MB |

Most of that is the compiled rule set and the tagger dictionary, which is why
the floor and an 11 KB document cost nearly the same. The collector is given a
looser target while rules compile, which trades roughly 60 MB for a third of
the compile phase's processor time. These are single runs and should not be
read to the megabyte.

## 📐 Markup

A linter has to find the prose inside a document, and text it never sees is a
rule that silently does not run there.

[textbench][textbench] measures that and nothing else. Its documents are
ordinary technical writing with two kinds of nonsense word scattered through
them: one in prose (headings, link text, table cells) which a tool should
report, and one in the places that are not prose (code blocks, URLs, comments)
which it should ignore. Both are lowercase letters only, so no tool's filters
can skip them for a reason unrelated to syntax. Spell check runs alone, since
that is the rule every tool has. From `results-pin.json`:

| document | reported | missed | leaked |
|---|---|---|---|
| `bench.md` | 1004 / 1004 | 0 | 0 |
| `bench.adoc` | 1163 / 1203 | 40 | 0 |
| `bench.js` | 682 / 682 | 0 | 120 |

**missed** is prose the tool never saw. **leaked** is markup it read as prose,
which reaches the writer as a false positive. The two fail in opposite
directions and neither is a score on its own — a tool that reported every token
would miss nothing and be unusable.

JavaScript inverts the question, since a source file is almost all not-prose
and the comments are the only islands of it. Vale finds every marker there and
leaks 120, which is the row to read if this style is pointed at source files.

## 🚫 What these numbers are not

**Not equivalent to running Harper.** This style implements 455 of Harper's 823
linters and does no spell checking, so it is doing less work than the checker it
is ported from. [DIFFERENCES.md](DIFFERENCES.md) is where that is accounted for.

**Not multi-file.** One process over one file. Vale lints files in parallel and
amortises the floor across them, which changes the picture for a repository-wide
run.

**Not your machine.** One Apple M1, one macOS version, warm page cache, nothing
else running.

[hyperfine]: https://github.com/sharkdp/hyperfine
[textbench]: https://github.com/jdkato/textbench
