package model

// DevHold reports whether the owner ask of H item h is a technical problem
// for the foreman development session instead of the owner (D-110 2): H5
// (rescues failed repeatedly) and H7 (infrastructure failure at its cap).
// H1-H4 and H6 are decisions only the owner can make.
func DevHold(h string) bool { return h == "H5" || h == "H7" }

// DevHoldsSQL is the SQL list "('H5', 'H7')" of the H items DevHold accepts,
// for queries that leave those asks out of the owner's channel.
func DevHoldsSQL() string { return "('H5', 'H7')" }
