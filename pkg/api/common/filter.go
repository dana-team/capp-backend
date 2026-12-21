package common

// FilterParam is the query parameter that filters a list endpoint, the same
// way on every resource type whatever stores it. Each value is
// "<field>=<value>", an exact match; the parameter may repeat, and an object
// is listed only when it matches all of them. For example:
//
//	?filter=labels.studio.rcs.dana.io/app=tickets
//
// Each endpoint names the fields it filters on, and any other field is
// refused with 400. "labels.<key>" matches the object's label <key>; the
// namespaced lists of Capps, Functions, Secrets and ConfigMaps take it.
const FilterParam = "filter"

// FilterLabelsField is the prefix of a filter field that matches a label.
const FilterLabelsField = "labels."
