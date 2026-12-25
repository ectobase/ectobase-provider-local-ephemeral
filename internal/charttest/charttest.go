// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package charttest holds the Helm chart's flags to those of the binaries.
package charttest

import (
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// Chart is the chart's directory.
var Chart = func() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "../../deploy/helm/ectobase-provider-local-ephemeral")
}()

// Args are the args of the container component, in the workload of that name, as the chart
// renders them with set (helm's --set).
func Args(t *testing.T, component string, set ...string) []string {
	t.Helper()
	cmd := exec.Command("helm", "template", "r", Chart, "--namespace", "ectobase-system", "--set", strings.Join(set, ","))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template: %v (helm is in the dev shell)", err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(out)), 4096)
	for {
		var o unstructured.Unstructured
		if err := dec.Decode(&o.Object); errors.Is(err, io.EOF) {
			t.Fatalf("the chart renders no %s", component)
		} else if err != nil {
			t.Fatal(err)
		}
		containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
		for _, c := range containers {
			if c := c.(map[string]any); c["name"] == component {
				args, _, _ := unstructured.NestedStringSlice(c, "args")
				return args
			}
		}
	}
}

// Flags checks args, those of the chart's component, against the binary's flags fs and
// parse. Each flag has a value in values.yaml, and is rendered at its default, apart from
// those in others: the chart sets them by itself, or a test has to.
func Flags[C any](t *testing.T, component string, args []string, fs *flag.FlagSet, parse func([]string) (C, error), others ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(Chart, "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	flags, _, _ := unstructured.NestedMap(values, component, "flags")
	fs.VisitAll(func(f *flag.Flag) {
		if _, ok := flags[f.Name]; !ok && !strings.HasPrefix(f.Name, "zap-") && !slices.Contains(others, f.Name) {
			t.Errorf("--%s has no value in the chart", f.Name)
		}
	})
	want, err := parse(slices.DeleteFunc(slices.Clone(args), func(a string) bool {
		name, _, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		return !slices.Contains(others, name)
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parse(args); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the chart's flags %q give\n%+v\nand not the defaults\n%+v\n(%v)", args, got, want, err)
	}
}
