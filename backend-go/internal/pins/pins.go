// Package pins has the PINs people log in with at home.
package pins

import (
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// HashPIN is how a PIN is stored: bcrypt at this cost. It is slow on purpose, so never call it in a transaction.
func HashPIN(pin string, cost int) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), cost)
	if err != nil {
		return "", fmt.Errorf("hashing a PIN: %w", err)
	}
	return string(hash), nil
}
