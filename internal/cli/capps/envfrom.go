package capps

import (
	"fmt"
	"strings"

	apitypes "github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/spf13/cobra"
)

const envFromFlag = "env-from"

func addEnvFromFlag(cmd *cobra.Command, v *[]string, note string) {
	cmd.Flags().StringArrayVar(v, envFromFlag, nil,
		"inject every key of a ConfigMap or Secret as an environment variable: configmap/<name>[:PREFIX] or secret/<name>[:PREFIX] ("+note+")")
}

// applyEnvFromFlag sets the request's envFrom when the flag was given.
func applyEnvFromFlag(cmd *cobra.Command, req *apitypes.CappRequest, values []string) error {
	if !cmd.Flags().Changed(envFromFlag) {
		return nil
	}
	sources, err := parseEnvFrom(values)
	if err != nil {
		return err
	}
	req.EnvFrom = sources
	return nil
}

// parseEnvFrom converts ["configmap/<name>[:PREFIX]", ...] into envFrom
// sources. A single empty value gives an empty, non-nil list, which clears the
// sources on update.
func parseEnvFrom(values []string) ([]apitypes.EnvFromSource, error) {
	sources := make([]apitypes.EnvFromSource, 0, len(values))
	if len(values) == 1 && values[0] == "" {
		return sources, nil
	}
	for _, v := range values {
		object, prefix, hasPrefix := strings.Cut(v, ":")
		if hasPrefix && prefix == "" {
			return nil, fmt.Errorf("--%s %q: prefix must not be empty after ':'", envFromFlag, v)
		}
		collection, name, err := parseObjectRef(envFromFlag, object)
		if err != nil {
			return nil, err
		}
		source := apitypes.EnvFromSource{Prefix: prefix}
		ref := &apitypes.EnvSourceRef{Name: name}
		if collection == secretsCollection {
			source.SecretRef = ref
		} else {
			source.ConfigMapRef = ref
		}
		sources = append(sources, source)
	}
	return sources, nil
}
