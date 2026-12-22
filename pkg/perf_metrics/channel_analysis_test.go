package perfmetrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnalysisBucketSummaryPreservesMixedIntervals(t *testing.T) {
	child := analysisBucket{
		analysisStats: analysisStats{TimedAttempts: 4},
		starts:        make([]int64, 0, 4),
		ends:          make([]int64, 0, 4),
		lateStarts:    []int64{1000},
		lateEnds:      []int64{3500},
	}
	child.starts = append(child.starts, 2000, 3000, 4000)
	child.ends = append(child.ends, 2500, 3500, 4500)

	row := child.summary(analysisLabel{}, 5, true, true)
	require.NotNil(t, row.Average)
	assert.InDelta(t, 0.8, *row.Average, 0.000001)
	assert.Equal(t, 2, *row.Peak)

	var parent analysisBucket
	parent.merge(&child)
	parentRow := parent.summary(analysisLabel{}, 5, true, true)
	assert.Equal(t, row.Average, parentRow.Average)
	assert.Equal(t, row.Peak, parentRow.Peak)
	assert.Equal(t, []int64{2000, 3000, 4000}, child.starts)
	assert.Equal(t, []int64{2500, 3500, 4500}, child.ends)
}
