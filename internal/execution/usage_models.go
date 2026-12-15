package execution

import (
	"context"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

func recordObservedModel(ctx context.Context, event copilot.SessionEvent) {
	if usage, ok := event.Data.(*copilot.AssistantUsageData); ok && usage != nil {
		usagetelemetry.RecordModel(ctx, usage.Model)
	}
}
