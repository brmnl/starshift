package cli

// maxSuggestionDistance is the largest number of characters by which a
// typed name may differ from an existing one to be suggested.
const maxSuggestionDistance = 2

// closestName returns the name that differs least from typed, when one
// differs by at most maxSuggestionDistance characters. Among names at the
// same distance the first one wins.
func closestName(typed string, names []string) (string, bool) {
	best, bestDistance := "", maxSuggestionDistance+1
	for _, name := range names {
		if d := distance(typed, name); d < bestDistance {
			best, bestDistance = name, d
		}
	}
	return best, best != ""
}

// distance returns the number of single-character insertions, deletions,
// substitutions and swaps of neighbours that turn a into b.
func distance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	// rows[i][j] is the distance between the first i runes of a and the
	// first j runes of b.
	rows := make([][]int, len(ra)+1)
	for i := range rows {
		rows[i] = make([]int, len(rb)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			rows[i][j] = min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(ra)][len(rb)]
}
