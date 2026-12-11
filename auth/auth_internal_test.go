package auth

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestDummyHashMatchesCost(t *testing.T) {
	cost, err := bcrypt.Cost(dummyHash)
	if err != nil {
		t.Fatal(err)
	}
	if cost != bcryptCost {
		t.Fatalf("dummyHash has cost %d, want %d: regenerate it so unknown emails take as long as wrong passwords", cost, bcryptCost)
	}
}
