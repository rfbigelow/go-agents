package agent

import (
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// RunResult describes how a Run ended (S2.2). It is meaningful only when
// Run returned a nil error; otherwise it is the zero value.
type RunResult struct {
	// Text is the text of the final response. Text from earlier turns of
	// the run is not included.
	Text string

	// StopReason is why the model stopped, as reported by the API. It is
	// empty when the final response has none, such as a message
	// substituted by a hook (S2.10).
	StopReason anthropic.StopReason

	// StopDetails is the API's details about the stop. It is set only for
	// refusals, and its fields may be empty even then.
	StopDetails anthropic.RefusalStopDetails
}

// Complete reports whether the model finished its response, rather than
// being cut off, refusing, or stopping early for another reason. Stop
// reasons the library does not recognize count as incomplete.
//
// Check Run's error first: the zero RunResult returned with an error has
// no stop reason, so Complete reports true for it.
func (r RunResult) Complete() bool {
	switch r.StopReason {
	case anthropic.StopReasonEndTurn, anthropic.StopReasonStopSequence, "":
		return true
	}
	return false
}

// stopDescription names the stop reason and, for a refusal, its category and
// explanation when the API gives them.
func (r RunResult) stopDescription() string {
	s := "stop reason " + string(r.StopReason)
	if c := r.StopDetails.Category; c != "" {
		s += fmt.Sprintf(" (category: %s)", c)
	}
	if e := r.StopDetails.Explanation; e != "" {
		s += ": " + e
	}
	return s
}

// newRunResult builds the result of a run that ended with response.
func newRunResult(response anthropic.Message) RunResult {
	var text strings.Builder
	for _, block := range response.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return RunResult{
		Text:        text.String(),
		StopReason:  response.StopReason,
		StopDetails: response.StopDetails,
	}
}
