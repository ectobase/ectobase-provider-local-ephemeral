// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package v1alpha1 is the local-ephemeral.ectobase.dev/v1alpha1 API: the volume
// provider's own records. Nobody else writes them, and no user needs them.
// +kubebuilder:object:generate=true
// +groupName=local-ephemeral.ectobase.dev
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is local-ephemeral.ectobase.dev/v1alpha1.
	GroupVersion = schema.GroupVersion{Group: "local-ephemeral.ectobase.dev", Version: "v1alpha1"}
	// SchemeBuilder registers the group's types.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)
	// AddToScheme adds the group's types to a scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &EphemeralVolumeRecord{}, &EphemeralVolumeRecordList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
