package utils

import "strconv"

// ParseComputeID accepts unsigned decimal IDs and zero-valued cursors.
// Keep the result representable in both native integers and signed DB columns.
func ParseComputeID(s string) (uint, error) {
	if len(s) == 0 || s[0] < '0' || s[0] > '9' {
		return 0, strconv.ErrSyntax
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	return uint(n), nil
}
