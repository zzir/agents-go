// Package imlimits defines shared limits for Slack image attachments.
package imlimits

// The count and byte limits apply to one Slack message, before and after image normalization.
const (
	MaxImages     = 4
	MaxImageBytes = 5 << 20
	MaxBatchBytes = 12 << 20
)
