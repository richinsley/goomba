package spec_test

import (
	"fmt"
	"log"

	"github.com/richinsley/goomba/record"
	"github.com/richinsley/goomba/spec"
)

// Ask whether a package satisfies a match spec.
func ExampleParseMatchSpec() {
	ms, err := spec.ParseMatchSpec("numpy >=1.26,<2")
	if err != nil {
		log.Fatal(err)
	}
	for _, v := range []string{"1.25.2", "1.26.4", "2.0.0"} {
		fmt.Println(v, ms.Matches(&record.PackageRecord{Name: "numpy", Version: v}))
	}
	// Output:
	// 1.25.2 false
	// 1.26.4 true
	// 2.0.0 false
}

// Conda orders versions by its own rules.
func ExampleVersion_Compare() {
	parse := func(s string) spec.Version {
		v, err := spec.ParseVersion(s)
		if err != nil {
			log.Fatal(err)
		}
		return v
	}
	fmt.Println(parse("1.9").Compare(parse("1.10")))
	fmt.Println(parse("2.0rc1").Compare(parse("2.0")))
	fmt.Println(parse("1!0.5").Compare(parse("9.0"))) // an epoch wins
	// Output:
	// -1
	// -1
	// 1
}
