package main

import (
	"math/bits"
	"strings"
)

// Harper names a word's lemma by a hash, not by the word. To turn the hash
// back into a word, every word is hashed the same way: foldhash's fixed
// state over the word's lowercase characters, as Rust hashes a slice of
// `char` -- its length, then each character as a u32.

const (
	hashSeed    = 0x082efa98ec4e6c89
	hashSponge0 = 0xc0ac29b7c97c50dd
)

// wordID is Harper's WordId for a word.
func wordID(word string) uint64 {
	chars := []rune(strings.ToLower(normalize(word)))

	h := hasher{acc: hashSeed}
	h.write(uint64(len(chars)), 64)
	for _, c := range chars {
		h.write(uint64(c), 32)
	}
	return h.sum()
}

// normalize folds the quotes and dashes Harper treats as one.
func normalize(word string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '‘', '’', 'ʼ', '＇':
			return '\''
		case '“', '”', '＂':
			return '"'
		case '–', '—', '−', '－':
			return '-'
		}
		return r
	}, word)
}

// hasher gathers numbers into 128 bits and folds them in when they are full.
type hasher struct {
	acc    uint64
	lo, hi uint64
	n      uint
}

func (h *hasher) write(x uint64, size uint) {
	if h.n+size > 128 {
		h.acc = fold(h.lo^h.acc, h.hi^hashSponge0)
		h.lo, h.hi, h.n = x, 0, size
		return
	}
	if h.n < 64 {
		h.lo |= x << h.n
		if h.n > 0 && h.n+size > 64 {
			h.hi |= x >> (64 - h.n)
		}
	} else {
		h.hi |= x << (h.n - 64)
	}
	h.n += size
}

func (h *hasher) sum() uint64 {
	if h.n > 0 {
		return fold(h.lo^h.acc, h.hi^hashSponge0)
	}
	return h.acc
}

// fold multiplies to 128 bits and folds the halves together.
func fold(x, y uint64) uint64 {
	hi, lo := bits.Mul64(x, y)
	return lo ^ hi
}
