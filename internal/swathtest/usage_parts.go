// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "github.com/varveio/varve/internal/apiv1"

// EveryPart asks a usage report for every part.
var EveryPart = []apiv1.UsagePart{
	apiv1.UsagePartPanelPath, apiv1.UsagePartUnfiltered, apiv1.UsagePartTimeline, apiv1.UsagePartAges,
	apiv1.UsagePartSizeBands, apiv1.UsagePartTypes, apiv1.UsagePartLargestFiles,
	apiv1.UsagePartLargestOnePercentSizeBytes, apiv1.UsagePartMedianBytes, apiv1.UsagePartDescribed,
	apiv1.UsagePartInspection, apiv1.UsagePartTags, apiv1.UsagePartHints, apiv1.UsagePartKinds, apiv1.UsagePartSpace,
}
