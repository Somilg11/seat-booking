package booking

import "strconv"

// Movie describes a screening and its seat layout.
type Movie struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Rows        int    `json:"rows"` // at most 26: rows are labelled A-Z
	SeatsPerRow int    `json:"seats_per_row"`
}

// SeatIDs returns every seat in the layout: A1, A2, ... B1, B2, ...
func (m Movie) SeatIDs() []string {
	ids := make([]string, 0, m.Rows*m.SeatsPerRow)
	for r := range m.Rows {
		for s := 1; s <= m.SeatsPerRow; s++ {
			ids = append(ids, string(rune('A'+r))+strconv.Itoa(s))
		}
	}
	return ids
}

// DefaultMovies is the built-in catalog.
var DefaultMovies = []Movie{
	{ID: "inception", Title: "Inception", Rows: 5, SeatsPerRow: 8},
	{ID: "dune", Title: "Dune: Part Two", Rows: 4, SeatsPerRow: 6},
}
