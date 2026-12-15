package common

// ClientLabelPrefixes are the label key prefixes a client may set, in the
// "labels" field of a create or update request, on the Capps, Functions,
// Secrets and ConfigMaps it writes. Every other label belongs to the API or
// the platform (such as the label that marks objects the API manages), so a
// request that names one is refused.
//
// studio.rcs.dana.io/ is RCS Studio's: it labels each object of an app it
// publishes with the app's name (studio.rcs.dana.io/app).
var ClientLabelPrefixes = []string{"studio.rcs.dana.io/"}

// LabelSelectorParam is the query parameter of the namespaced list endpoints
// of Capps, Functions, Secrets and ConfigMaps that filters the list by label,
// in Kubernetes label selector syntax (for example
// "studio.rcs.dana.io/app=tickets").
const LabelSelectorParam = "labelSelector"
