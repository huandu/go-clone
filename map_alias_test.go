// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import "testing"

func TestSlowlyPreservesMapAliasesAcrossTypes(t *testing.T) {
	type namedMap map[string]interface{}
	type otherMap map[string]interface{}

	source := make(map[string]interface{})
	source["self"] = namedMap(source)

	cloned := Slowly(source).(map[string]interface{})
	self := cloned["self"].(namedMap)
	self["updated"] = true
	if cloned["updated"] != true {
		t.Fatal("writing through the named map in the cycle did not update the cloned root map")
	}
	if _, ok := source["updated"]; ok {
		t.Fatal("writing to the clone updated the source map")
	}

	type settings struct {
		Named    namedMap
		Other    otherMap
		Plain    map[string]interface{}
		Distinct namedMap
		Nil      namedMap
	}
	input := settings{
		Named:    namedMap(source),
		Other:    otherMap(source),
		Plain:    source,
		Distinct: make(namedMap),
	}
	got := Slowly(input).(settings)
	got.Named["setting"] = 42
	if got.Other["setting"] != 42 || got.Plain["setting"] != 42 {
		t.Fatal("views of the same cloned map do not share writes")
	}
	if len(got.Distinct) != 0 || got.Distinct == nil || got.Nil != nil {
		t.Fatal("a distinct map or a nil map changed")
	}
}

func TestSlowlyRepairsFieldPointersThroughMapAliases(t *testing.T) {
	type item struct {
		values []int
	}
	type namedMap map[string]*item
	type collection struct {
		Plain map[string]*item
		Named namedMap
		Item  item
	}

	source := &collection{Item: item{values: []int{1}}}
	source.Plain = map[string]*item{"item": &source.Item}
	source.Named = namedMap(source.Plain)

	cloned := Slowly(source).(*collection)
	if cloned.Plain["item"] != &cloned.Item || cloned.Named["item"] != &cloned.Item {
		t.Fatal("references through the cloned map must point to the cloned struct field")
	}
	delete(cloned.Named, "item")
	if _, ok := cloned.Plain["item"]; ok {
		t.Fatal("deleting through the named map did not update its other view")
	}
	if source.Plain["item"] != &source.Item {
		t.Fatal("deleting from the clone updated the source map")
	}
}
