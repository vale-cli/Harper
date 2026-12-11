# Benchmarks

What this style costs to run, beside what Harper costs on the same files.

## 📌 The pin

| | |
|---|---|
| Vale | built from `vale-cli/vale`, branch `v3`: commit `96031a58`, which no release has yet |
| This style | `dist/Harper.zip`, built by `make package`: 827 rules |
| Harper | `harper-cli` from `v2.7.0`, commit `dc1182c`, release build |
| Machine | Apple M1, 8 cores, macOS 15.7.9 |
| Measured on | 2026-12-11 |
| Timing and memory | `/usr/bin/time -l`, one run each: wall clock, user CPU, peak RSS |

```sh
vale --output=line --no-global --config=bench.ini FILE
harper-cli lint FILE
```

## 📏 Running the measurements

```sh
make measure        # score against Harper
make verify         # replay every example through Vale and compare
```

`measure` runs both tools over the same text and matches findings by position.
The text is Harper's own examples, extracted by `cmd/corpusgen`: every sentence
its rules are tested against, right and wrong alike. It prints the score and
the rules on each side of any gap; [DIFFERENCES.md](DIFFERENCES.md) is where
that score is accounted for.

`verify` runs each `.weir` example through Vale, applies the fix, and compares
against Harper's own output. It also runs `cmd/offcheck`, which rechecks the
list of linters Harper ships disabled so a release that enables one fails here.

## ⏱️ Time

Both tools run every rule they have, spelling included, in one process over
one file.

| input | size | this style, wall | this style, CPU | Harper, wall |
|---|---|---|---|---|
| empty | 0 B | 0.13 s | 0.29 s | 0.36 s |
| `essay.md` | 11.4 KB | 0.42 s | 0.66 s | 1.60 s |
| `bench.md` | 301 KB | 5.61 s | 6.91 s | 16.24 s |
| `bench.adoc` | 301 KB | 5.46 s | 6.83 s | not measured |
| `corpus.txt` | 668 KB | 22.45 s | 48.31 s | 20.88 s |

The empty file is the floor: start-up and rule compilation.

`bench.md` and `bench.adoc` are [textbench][textbench]'s documents, which hold
several thousand made-up words. Each is a spelling finding, and both tools
spend much of their time there on those.

`corpus.txt` is not prose. It is every sentence Harper's rules are tested
against, one per paragraph, so it is far denser in errors than anything a
person writes, and a plain-text file is a single block to Vale. It is the
input this port is scored on, not a workload. CPU exceeds wall clock there
because rules run across cores on a large block.

Where the time goes on `bench.md`: about 1 s is Vale and the 599 rules that
are plain checks, about 1 s is reading each paragraph into Harper's tokens and
tags, and the rest is the 228 `script` rules and the memory they turn over. A
script rule builds its expression once, in its `setup`, and is not run on a
block with none of the words the expression needs.

## 🧠 Memory

Peak resident set size, one run each:

| input | this style | Harper |
|---|---|---|
| empty | 224 MB | 211 MB |
| `essay.md` | 210 MB | 262 MB |
| `bench.md` | 369 MB | 387 MB |
| `bench.adoc` | 356 MB | not measured |
| `corpus.txt` | 1,440 MB | 418 MB |

The floor is the compiled rule set and the dictionary. The corpus is the
outlier because it is one block: every paragraph's tokens are held at once for
the rules to share. These are single runs and should not be read to the
megabyte.

## 📐 Markup

A linter has to find the prose inside a document, and text it never sees is a
rule that silently does not run there.

[textbench][textbench] measures that and nothing else. Its documents are
ordinary technical writing with two kinds of nonsense word scattered through
them: one in prose (headings, link text, table cells) which a tool should
report, and one in the places that are not prose (code blocks, URLs, comments)
which it should ignore. Both are lowercase letters only, so no tool's filters
can skip them for a reason unrelated to syntax. Spell check runs alone, since
that is the rule every tool has. From `results-pin.json`, measured on
2026-08-03 with Vale v3.17.0:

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

**Not a benchmark of the two engines.** One run each, start-up included,
because that is what a writer waits for. `harper-cli` is Harper's own command
line; its editor integrations keep a process warm and pay start-up once.

**Not multi-file.** One process over one file. Vale lints files in parallel and
amortizes the floor across them, which changes the picture for a repository-wide
run.

**Not your machine.** One Apple M1, one macOS version, warm page cache, nothing
else running.

[textbench]: https://github.com/jdkato/textbench
