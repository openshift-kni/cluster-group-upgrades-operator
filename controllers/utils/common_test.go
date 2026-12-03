package utils

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewSafeResourceNames(t *testing.T) {

	// A name longer than the budget is truncated to exactly maxLength. The
	// namespace no longer affects the length: the generated name is
	// "<base>-<suffix>" and never contains the namespace.
	name := "cnfdf18-new-common-cnfdf18-looooong-subscriptions-policy-config"
	safeName := NewSafeResourceName(name, "", MaxPolicyNameLengthExcludingTheDot)
	assert.Equal(t, MaxPolicyNameLengthExcludingTheDot, len(safeName))
	assert.Equal(t, name[:MaxPolicyNameLengthExcludingTheDot-6]+"-", safeName[:MaxPolicyNameLengthExcludingTheDot-5])

	// A name that already fits is left untouched apart from the random suffix.
	name = "cnfdf18-new-common-cnfdf18-looooong-subscriptions-policy-placement"
	safeName = NewSafeResourceName(name, "", MaxObjectNameLength)
	assert.Equal(t, len(name)+6, len(safeName))
	assert.Equal(t, name+"-", safeName[:len(name)+1])

	// A fixed suffix is appended verbatim after truncation.
	name = "cnfdf18-new-common-cnfdf18-looooong-subscriptions-policy-config"
	safeName = NewSafeResourceName(name, "kuttl", MaxPolicyNameLengthExcludingTheDot)
	assert.Equal(t, MaxPolicyNameLengthExcludingTheDot, len(safeName))
	assert.Equal(t, name[:MaxPolicyNameLengthExcludingTheDot-6]+"-kuttl", safeName)

	name = "cnfdf18-new-common-cnfdf18-looooong-subscriptions-policy-placement"
	safeName = NewSafeResourceName(name, "kuttl", MaxObjectNameLength)
	assert.Equal(t, len(name)+6, len(safeName))
	assert.Equal(t, name+"-kuttl", safeName)

	name = "cgu-sriov-cloudransno-site9-spree-lb-du-cvslcm-4.14.0-rc.4-config"
	safeName = NewSafeResourceName(name, "", MaxPolicyNameLengthExcludingTheDot)
	assert.Equal(t, MaxPolicyNameLengthExcludingTheDot, len(safeName))
	assert.Equal(t, name[:MaxPolicyNameLengthExcludingTheDot-6]+"-", safeName[:MaxPolicyNameLengthExcludingTheDot-5])

	// A fixed suffix longer than RandomNameSuffixLength is capped to that length
	// (the NameSuffixAnnotation is only meant for short deterministic kuttl
	// suffixes), so the truncated base shrinks by RandomNameSuffixLength+1 and the
	// suffix itself is truncated.
	name = "cgu-sriov-cloudransno-site9-spree-lb-du-cvslcm-4.14.0-rc.4"
	safeName = NewSafeResourceName(name, "12345678", MaxPolicyNameLengthExcludingTheDot)
	assert.Equal(t, MaxPolicyNameLengthExcludingTheDot, len(safeName))
	assert.Equal(t, name[:MaxPolicyNameLengthExcludingTheDot-RandomNameSuffixLength-1]+"-12345", safeName)

	// ACM-51508: a batch Placement base built from a long CGU name plus a long
	// policy name (the ERICSSON5G-536 style combination) would exceed the 63
	// character label-value limit if left uncapped. With MaxPlacementNameLength
	// it is truncated to exactly 63 and still ends with the random suffix.
	name = "cgu-ericsson5g-536-ericsson5g-536-common-subscriptions-policy-placement"
	assert.Greater(t, len(name), MaxPlacementNameLength, "test input must exceed the cap to exercise truncation")
	safeName = NewSafeResourceName(name, "abcde", MaxPlacementNameLength)
	assert.Equal(t, MaxPlacementNameLength, len(safeName))
	assert.LessOrEqual(t, len(safeName), MaxPlacementNameLength)
	assert.True(t, strings.HasSuffix(safeName, "-abcde"))

	// A random suffix still keeps the capped name at or below 63 characters.
	safeName = NewSafeResourceName(name, "", MaxPlacementNameLength)
	assert.LessOrEqual(t, len(safeName), MaxPlacementNameLength)

	// ACM-51508: an over-long fixed suffix must not panic (it used to drive
	// maxGeneratedNameLength negative and slice out of range). It is capped to
	// RandomNameSuffixLength and the name stays within the limit.
	safeName = NewSafeResourceName(name, strings.Repeat("x", 80), MaxPlacementNameLength)
	assert.LessOrEqual(t, len(safeName), MaxPlacementNameLength)
	assert.True(t, strings.HasSuffix(safeName, "-xxxxx"))

	// Placement names stay unique across policies/CGUs: different bases yield
	// different safe names.
	safeA := NewSafeResourceName("cgu-a-policy-one-placement", "abcde", MaxPlacementNameLength)
	safeB := NewSafeResourceName("cgu-a-policy-two-placement", "abcde", MaxPlacementNameLength)
	assert.NotEqual(t, safeA, safeB)
}
