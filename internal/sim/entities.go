package sim

// Entity shapes mirror the Razorpay REST API closely enough that an unmodified
// merchant integration cannot tell the difference for the Orders/Payments/
// Refunds/Disputes surface we cover. Amounts are integer paise; timestamps are
// Unix seconds. Exact divergences from real Razorpay are tracked in FIDELITY.md
// (measured in M6), never guessed at here.

// Order status values. Razorpay: created -> attempted -> paid.
const (
	OrderCreated   = "created"
	OrderAttempted = "attempted"
	OrderPaid      = "paid"
)

// Payment status values. Razorpay UPI lifecycle:
// created -> authorized -> captured, or -> failed. A "refunded" status is
// reported once the full captured amount has been refunded.
const (
	PaymentCreated    = "created"
	PaymentAuthorized = "authorized"
	PaymentCaptured   = "captured"
	PaymentFailed     = "failed"
	PaymentRefunded   = "refunded"
)

// Refund status values. Razorpay: created/pending -> processed, or failed.
const (
	RefundPending   = "pending"
	RefundProcessed = "processed"
	RefundFailed    = "failed"
)

// Refund speed.
const (
	RefundNormal  = "normal"
	RefundInstant = "instant"
)

// Dispute status values (simplified lifecycle). Razorpay: open -> under_review
// -> won | lost.
const (
	DisputeOpen        = "open"
	DisputeUnderReview = "under_review"
	DisputeWon         = "won"
	DisputeLost        = "lost"
)

// Order is a Razorpay-shaped order entity.
type Order struct {
	ID         string `json:"id"`
	Entity     string `json:"entity"` // always "order"
	Amount     int64  `json:"amount"`
	AmountPaid int64  `json:"amount_paid"`
	AmountDue  int64  `json:"amount_due"`
	Currency   string `json:"currency"`
	Receipt    string `json:"receipt,omitempty"`
	Status     string `json:"status"`
	Attempts   int    `json:"attempts"`
	CreatedAt  int64  `json:"created_at"`
}

// Payment is a Razorpay-shaped payment entity. RefundStatus is a pointer so it
// marshals to JSON null until a refund occurs, matching Razorpay.
type Payment struct {
	ID             string  `json:"id"`
	Entity         string  `json:"entity"` // always "payment"
	Amount         int64   `json:"amount"`
	Currency       string  `json:"currency"`
	Status         string  `json:"status"`
	OrderID        string  `json:"order_id"`
	Method         string  `json:"method"` // "upi"
	AmountRefunded int64   `json:"amount_refunded"`
	RefundStatus   *string `json:"refund_status"`
	Captured       bool    `json:"captured"`
	Description    string  `json:"description,omitempty"`
	VPA            string  `json:"vpa,omitempty"`
	Email          string  `json:"email,omitempty"`
	Contact        string  `json:"contact,omitempty"`
	ErrorCode      string  `json:"error_code,omitempty"`
	ErrorReason    string  `json:"error_reason,omitempty"`
	CreatedAt      int64   `json:"created_at"`
}

// Refund is a Razorpay-shaped refund entity.
type Refund struct {
	ID        string `json:"id"`
	Entity    string `json:"entity"` // always "refund"
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	PaymentID string `json:"payment_id"`
	Status    string `json:"status"`
	Speed     string `json:"speed_processed,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// Dispute is a simplified Razorpay-shaped dispute entity.
type Dispute struct {
	ID        string `json:"id"`
	Entity    string `json:"entity"` // always "dispute"
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Status    string `json:"status"`
	Phase     string `json:"phase"` // e.g. "chargeback"
	CreatedAt int64  `json:"created_at"`
}

// errorResponse mirrors Razorpay's error envelope: {"error": {...}}.
type errorResponse struct {
	Error APIError `json:"error"`
}

// APIError is the Razorpay-shaped error a simulator operation returns. It
// implements the error interface so callers in other packages can handle it
// directly.
type APIError struct {
	Code        string `json:"code"`
	Description string `json:"description"`
	Reason      string `json:"reason,omitempty"`
	Source      string `json:"source,omitempty"`
	Step        string `json:"step,omitempty"`
}

// Error implements the error interface.
func (e *APIError) Error() string { return e.Code + ": " + e.Description }

// Razorpay error codes we emit.
const (
	errBadRequest   = "BAD_REQUEST_ERROR"
	errServerError  = "SERVER_ERROR"
	errGatewayError = "GATEWAY_ERROR"
)
