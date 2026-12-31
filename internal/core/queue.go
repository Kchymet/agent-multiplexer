package core

// The user question queue (internal/queue): every pending question for the
// user, from any session, in one place — open AskUserQuestion prompts,
// permission requests, coordinators' `amux agent goal ask` questions, and
// decision_needed items in the global inbox. Live entries are derived by the
// daemon from runtime state at read time. Accepted answers are durable.
const (
	// QueryQueue reads the queue, its counts, the global inbox counts and the
	// workgroup summary (queue.Overview). Host, the admin console (read-only)
	// and the overseer may read it. Fields (optional): QueueAllField "1" also
	// lists dismissed entries and recent deliveries. An explicit entry ID on
	// the host connection requests a single delivery and its recovery text.
	QueryQueue = "queue"
	// ActionQueueAnswer answers one entry; the daemon delivers the answer to the
	// asking session on the host's (the user's) authority after re-checking the
	// entry against fresh state. Host only. Fields: QueueEntryField, and per
	// kind: QueueTextField (question, goal_input, decision_needed) or
	// QueueChoiceField (question: option labels, newline-separated), or
	// SteerDecision allow|deny (permission). A question also takes
	// QueueFormField: a JSON harnessproto.FormAnswer (question prompts v2,
	// docs/question-prompts.md), which carries every feature of the form.
	ActionQueueAnswer = "queue-answer"
	// ActionQueueDismiss hides an entry from the queue: a decision_needed item
	// is dismissed; a live question is hidden until it changes. Host only.
	// Fields: QueueEntryField.
	ActionQueueDismiss = "queue-dismiss"
)

// Queue fields.
const (
	QueueEntryField  = "entry"
	QueueTextField   = "text"
	QueueChoiceField = "choice"
	QueueAllField    = "all"
	QueueFormField   = "form"
	// QueueByField names the answerer for the entry's claim ("host" when
	// absent; direct sets "direct:<client>", the relay "cloud").
	QueueByField = "by"
	// QueueSessionField binds an answer to the session it was sent to (a
	// VerbAnswer steer): an entry of another session is "asker_gone".
	QueueSessionField = "session"
)
