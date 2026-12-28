// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import "testing"

type genericNamedMap[K comparable, V any] map[K]V

func TestSlowlyGenericNamedMapAliases(t *testing.T) {
	type holder struct {
		Plain map[string]int
		Named genericNamedMap[string, int]
	}

	src := map[string]int{"a": 1}
	dst := Slowly(holder{
		Plain: src,
		Named: genericNamedMap[string, int](src),
	})
	dst.Plain["a"] = 9
	if dst.Named["a"] != 9 {
		t.Fatal("generic named map view did not share the cloned map")
	}
	if src["a"] != 1 {
		t.Fatal("writing to the clone updated the source map")
	}
}
