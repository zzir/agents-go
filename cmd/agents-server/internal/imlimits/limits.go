// Package imlimits defines limits shared by Slack settings and the transport.
package imlimits

// Text limits count Unicode code points after trimming whitespace.
const (
	MaxNameChars        = 35
	MaxDescriptionChars = 300
)
