package lock_test

import (
	"fmt"
	"log"
	"os"

	"github.com/richinsley/goomba/lock"
)

// Look at what a lockfile would install.
func ExampleRead() {
	f, err := os.Open("testdata/example.lock.json")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	lf, err := lock.Read(f)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(lf.Platform, lf.Specs)
	for _, p := range lf.Packages {
		fmt.Println(p.Name, p.Version, p.SHA256[:12])
	}
	// Output:
	// linux-64 [python=3.11]
	// pip 26.0.1 8e0e8a6ff1bd
	// python 3.11.15 bf6a32c69889
	// tzdata 2025c 111111111111
}
