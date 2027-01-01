// Python's fnmatch: "*" also matches "/", and [!...] is what a character is not.
package swiftquality

import "slices"

// piece is one part of a pattern: "*", or a set of characters for the next one.
type piece struct {
	star    bool
	negated bool
	ranges  [][2]rune
}

func (p piece) has(char rune) bool {
	return p.negated != slices.ContainsFunc(p.ranges, func(r [2]rune) bool { return r[0] <= char && char <= r[1] })
}

// fnmatch matches the whole name.
func fnmatch(name, pattern string) bool {
	rest, pieces := characters(name), compile(characters(pattern))
	star, retry := -1, 0 // the last "*" and where the name goes on after it
	at := 0
	for next := 0; next < len(rest) || at < len(pieces); {
		switch {
		case at < len(pieces) && pieces[at].star:
			star, retry = at, next
			at++
		case at < len(pieces) && next < len(rest) && pieces[at].has(rest[next]):
			at, next = at+1, next+1
		case star >= 0 && retry < len(rest):
			retry++
			at, next = star+1, retry
		default:
			return false
		}
	}
	return true
}

func compile(pattern []rune) []piece {
	var pieces []piece
	for at := 0; at < len(pattern); at++ {
		switch char := pattern[at]; char {
		case '*':
			pieces = append(pieces, piece{star: true})
		case '?':
			pieces = append(pieces, piece{negated: true})
		case '[':
			end := classEnd(pattern, at+1)
			if end == len(pattern) { // never closed: a plain character
				pieces = append(pieces, piece{ranges: [][2]rune{{'[', '['}}})
				continue
			}
			pieces = append(pieces, class(pattern[at+1:end]))
			at = end
		default:
			pieces = append(pieces, piece{ranges: [][2]rune{{char, char}}})
		}
	}
	return pieces
}

// classEnd is the place of the "]" that closes a class; one that comes first is a character of it.
func classEnd(pattern []rune, at int) int {
	if at < len(pattern) && pattern[at] == '!' {
		at++
	}
	if at < len(pattern) && pattern[at] == ']' {
		at++
	}
	for at < len(pattern) && pattern[at] != ']' {
		at++
	}
	return at
}

// dash is the "-" between the ends of a range, and not the character.
const dash = -1

// class reads what stands between the brackets. A range whose end comes before its start is taken out with both ends,
// and what then comes first decides whether the class is negated.
func class(inner []rune) piece {
	var marked []rune
	for index, chunk := range chunks(inner) {
		if index > 0 {
			marked = append(marked, dash)
		}
		marked = append(marked, chunk...)
	}
	found := piece{}
	if len(marked) > 0 && marked[0] == '!' {
		found.negated, marked = true, marked[1:]
		if len(marked) > 0 && marked[0] == dash {
			marked[0] = '-'
		}
	}
	for at := 0; at < len(marked); at++ {
		from, to := marked[at], marked[at]
		if at+2 < len(marked) && marked[at+1] == dash {
			at += 2
			to = marked[at]
		}
		found.ranges = append(found.ranges, [2]rune{from, to})
	}
	return found
}

// chunks splits a class at the "-" of its ranges: a-cx-z is a, cx, z.
func chunks(inner []rune) [][]rune {
	var found [][]rune
	start, from := 0, 1
	if inner[0] == '!' {
		from = 2
	}
	for from < len(inner) {
		index := slices.Index(inner[from:], '-')
		if index < 0 {
			break
		}
		found = append(found, slices.Clone(inner[start:from+index]))
		start = from + index + 1
		from = start + 2
	}
	if start < len(inner) {
		found = append(found, slices.Clone(inner[start:]))
	} else {
		found[len(found)-1] = append(found[len(found)-1], '-')
	}
	for at := len(found) - 1; at > 0; at-- {
		if before := found[at-1]; before[len(before)-1] > found[at][0] {
			found[at-1] = append(before[:len(before)-1], found[at][1:]...)
			found = slices.Delete(found, at, at+1)
		}
	}
	return found
}
