// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package connection is what the volumeprovider tells the hosts' volumeplugin of a disk:
// the attributes of its VolumeConnection.
package connection

import (
	"fmt"
	"strconv"
)

const (
	size       = "sizeBytes"
	reference  = "imageReference"
	digest     = "imageDigest"
	imageBytes = "imageBytes"
	pullBytes  = "pullBytes"
)

// Attributes are what a disk is made of.
type Attributes struct {
	// SizeBytes is the size of the disk.
	SizeBytes int64
	// Reference, Digest and ImageBytes are its image, and the size of the disk in it. They
	// are empty for a disk that begins blank.
	Reference, Digest string
	ImageBytes        int64
	// PullBytes is the room that the host needs while it pulls the image.
	PullBytes int64
}

// Map returns a as the attributes of a connection.
func (a Attributes) Map() map[string]string {
	m := map[string]string{size: strconv.FormatInt(a.SizeBytes, 10)}
	if a.Digest != "" {
		m[reference], m[digest] = a.Reference, a.Digest
		m[imageBytes], m[pullBytes] = strconv.FormatInt(a.ImageBytes, 10), strconv.FormatInt(a.PullBytes, 10)
	}
	return m
}

// Parse is the reverse of Map.
func Parse(m map[string]string) (Attributes, error) {
	a := Attributes{Reference: m[reference], Digest: m[digest]}
	var err error
	if a.SizeBytes, err = positive(m, size); err != nil || a.Digest == "" {
		return a, err
	}
	if a.ImageBytes, err = positive(m, imageBytes); err != nil {
		return a, err
	}
	if a.PullBytes, err = positive(m, pullBytes); err != nil {
		return a, err
	}
	if a.ImageBytes > a.SizeBytes || a.PullBytes < a.ImageBytes {
		return a, fmt.Errorf("the image of %d bytes does not fit in the disk of %d, or in the %d of its pull", a.ImageBytes, a.SizeBytes, a.PullBytes)
	}
	return a, nil
}

func positive(m map[string]string, key string) (int64, error) {
	n, err := strconv.ParseInt(m[key], 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s is %q, not a positive number", key, m[key])
	}
	return n, nil
}
