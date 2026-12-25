// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// VolumeState is how far a volume is.
// +kubebuilder:validation:Enum=NotCreated;Provisioning;Ready;Failed
type VolumeState string

const (
	// VolumeNotCreated: only a release came so far. It keeps out what that release overtook.
	VolumeNotCreated VolumeState = "NotCreated"
	// VolumeProvisioning: its image was not found yet.
	VolumeProvisioning VolumeState = "Provisioning"
	// VolumeReady: disks can be made of it.
	VolumeReady VolumeState = "Ready"
	// VolumeFailed: its image cannot be used. That is final.
	VolumeFailed VolumeState = "Failed"
)

// Source is the image a volume was asked for with.
type Source struct {
	Reference string `json:"reference"`
	// +optional
	Digest string `json:"digest,omitempty"`
}

// Image is what a volume's source was found to be. Every disk of the volume is made of
// it, whatever its tag names later.
type Image struct {
	// Digest of the manifest or index.
	Digest string `json:"digest"`
	// VirtualSizeBytes is the size of the disk in it.
	VirtualSizeBytes int64 `json:"virtualSizeBytes"`
	// PullBytes is the room that a host needs while it pulls it.
	PullBytes int64 `json:"pullBytes"`
}

// Binding is the host that an attachment is authorized on.
type Binding struct {
	Revision     int64  `json:"revision"`
	HostName     string `json:"hostName"`
	HostUID      string `json:"hostUID"`
	CellUID      string `json:"cellUID"`
	InstanceUID  string `json:"instanceUID"`
	MachineEpoch int64  `json:"machineEpoch"`
}

// Attachment is a run of a VM that holds the volume. It has a disk of its own on its host.
type Attachment struct {
	ID    string `json:"id"`
	Epoch int64  `json:"epoch"`
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
	// SizeBytes is the size of its disk: that of the volume when it was published.
	SizeBytes int64 `json:"sizeBytes"`
	// +optional
	Binding *Binding `json:"binding,omitempty"`
}

// EphemeralVolumeRecordSpec is all the provider knows of a volume. The disks themselves
// are on the hosts, and nothing here says what is on them.
type EphemeralVolumeRecordSpec struct {
	// RequestedBytes is the size the volume was created with, SizeBytes the present one.
	RequestedBytes int64 `json:"requestedBytes"`
	SizeBytes      int64 `json:"sizeBytes"`
	// Source is unset for a volume whose disks begin blank.
	// +optional
	Source *Source `json:"source,omitempty"`
	// Image is set once the source was found.
	// +optional
	Image *Image      `json:"image,omitempty"`
	State VolumeState `json:"state"`
	// Reason and Message explain the state.
	// +optional
	Reason string `json:"reason,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
	// Subject is the volume's eri/subject SubjectState: its epochs, who holds it, what is
	// fenced, and what is delegated to a cell.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	Subject *runtime.RawExtension `json:"subject,omitempty"`
	// Attachments are those that hold the volume, neither released nor fenced.
	// +optional
	// +listType=map
	// +listMapKey=id
	Attachments []Attachment `json:"attachments,omitempty"`
}

// EphemeralVolumeRecord is the provider's record of one volume, named by the volume's UID.
// Every call to the provider is judged by it, and changes it in one conditional write.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.spec.state`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.source.reference`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.spec.attachments[*].binding.hostName`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type EphemeralVolumeRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec EphemeralVolumeRecordSpec `json:"spec"`
}

// EphemeralVolumeRecordList is a list of EphemeralVolumeRecords.
// +kubebuilder:object:root=true
type EphemeralVolumeRecordList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EphemeralVolumeRecord `json:"items"`
}
