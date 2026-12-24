package main

// The self-listing payloads. They live here and not in contracts/types because the
// pool contract is built from that package too, and the node approves the pool by
// its exact bytes: a new type there reorders the generated JSON code and makes
// another build of the same pool.

// ContractInfo is the node's answer to contracts.info (consensus 0.21.0).
//
//tinyjson:json
type ContractInfo struct {
	Owner     string   `json:"owner"`
	Build     string   `json:"build"`
	AllBuilds []string `json:"all_builds"`
	Queued    bool     `json:"queued"`
	FeeGate   bool     `json:"fee_gate"`
	AllFeeOk  bool     `json:"all_fee_ok"`
}

//tinyjson:json
type SetTokenBuildParams struct {
	Build    string `json:"build"` // "go:bafk...", as contracts.info writes it
	Approved bool   `json:"approved"`
}

//tinyjson:json
type SetBlockedNamesParams struct {
	Names   []string `json:"names"`
	Blocked bool     `json:"blocked"`
}

//tinyjson:json
type SetHeListParams struct {
	Contract string `json:"contract"`
}

//tinyjson:json
type SetListingOpenParams struct {
	Open bool `json:"open"`
}

// ListTokenParams names a token contract and the name it goes by. approve_listing
// takes the same two, so the DAO approves the contract it looked at.
//
//tinyjson:json
type ListTokenParams struct {
	Name     string `json:"name"`
	Contract string `json:"contract"`
}

//tinyjson:json
type DeclineListingParams struct {
	Name     string `json:"name"`
	Contract string `json:"contract"`
	Reason   string `json:"reason"`
}

//tinyjson:json
type SuspendListingParams struct {
	Name      string `json:"name"`
	Suspended bool   `json:"suspended"`
}

//tinyjson:json
type ListPoolParams struct {
	Token string `json:"token"`
	Pool  string `json:"pool"`
}
