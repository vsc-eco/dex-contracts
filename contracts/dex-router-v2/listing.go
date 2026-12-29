package main

import (
	"math/big"
	"strings"

	tinyjson "github.com/CosmWasm/tinyjson"

	ce "github.com/vsc-eco/dex-contracts/contracterrors"
	"github.com/vsc-eco/dex-contracts/contracts/types"
	"github.com/vsc-eco/dex-contracts/sdk"
)

// AUTO-LIST-1: a token's owner lists the token and its HBD pool themselves.
//
// What makes a stranger's contract safe to route through is its code, and its
// code over its whole life: an owner can deploy one build, let it write any
// balance, and then update to a build everybody trusts. So the router asks the
// node for every build a contract ever had or has queued (contracts.info), and
// takes the contract only if all of them are approved. It asks again on every
// swap and deposit: an update waits 48 hours before it runs, so the moment an
// owner queues other code the pool stops taking money and its LPs still have
// that time to leave. Withdrawals are never checked.
//
// Tokens and pools the DAO registered (register_token, register_pool) go through
// none of this.
//
// A new token can be asked for before it is made. Then "hive:{owner}:{what it should
// be}" stands for its contract, in list_token and in the DAO's answer: the yes is to
// exactly that. Only after it the mover makes the token and its pool, with what the
// owner paid it on Hive, and gives them to the owner. After a no it pays all back.

// State keys. A name is lowercase letters and digits, so '-' cannot occur in it.
const (
	keyListingOpen  = "lst-open"   // "1": list_token and list_pool are open
	keyHeList       = "lst-he"     // the HE list contract, set once
	keyTokenBuild   = "lst-build-" // lst-build-{build} -> "1": approved token build
	keyBlockedName  = "lst-block-" // lst-block-{name} -> "1": big-coin ticker
	keyPending      = "lst-pend-"  // lst-pend-{name}-{contract} -> "1"
	keyDeclined     = "lst-no-"    // lst-no-{name}-{contract} -> why, until the owner asks again
	keyApproved     = "lst-yes-"   // lst-yes-{name} -> what was asked for, until the mover lists it
	keyListing      = "lst-tok-"   // lst-tok-{name} -> {1|0}|{token contract}|{pool}, 1 for live
	heReservedKey   = "r|"         // HE list contract: r|{name} -> the HE issuer
	heFinalizedKey  = "f|"         // HE list contract: f|{name} -> the live token contract
	heMoverKey      = "mv"         // -> the account that carries out what issuers asked for
	tokenMigrateKey = "mig"        // migration build: absent, or migrationLive once live
	migrationLive   = "live"
	maxListedNames  = 200       // block_names: names per call
	maxReason       = 280       // decline_listing: characters
	tokenBuildStart = "go:bafk" // the form contracts.info writes a build in
	listingLive     = "1"
	listingOff      = "0"
)

// listing is one self-listed token.
type listing struct {
	live     bool
	contract string // the token contract
	pool     string // its HBD pool, "" until list_pool
}

// getListing reads a self-listed token; ok is false for every other asset.
func getListing(name string) (l listing, ok bool) {
	parts := strings.Split(getStr(keyListing+name), "|")
	if len(parts) != 3 {
		return listing{}, false
	}
	return listing{live: parts[0] == listingLive, contract: parts[1], pool: parts[2]}, true
}

func setListing(name string, l listing) {
	status := listingOff
	if l.live {
		status = listingLive
	}
	setStr(keyListing+name, status+"|"+l.contract+"|"+l.pool)
}

func abortInput(msg string) { ce.CustomAbort(ce.NewContractError(ce.ErrInput, msg)) }

func abortPermission(msg string) { ce.CustomAbort(ce.NewContractError(ce.ErrNoPermission, msg)) }

// activeUser is the account that made this call with its ACTIVE key. A posting
// key passes the node's caller check, and a contract caller has no key at all:
// both are refused.
func activeUser() string {
	env := sdk.GetEnv()
	caller := env.Caller.String()
	if strings.HasPrefix(caller, "contract:") {
		abortPermission("a contract cannot make this call")
	}
	for _, a := range env.Sender.RequiredAuths {
		if caller != "" && a.String() == caller {
			return caller
		}
	}
	abortPermission("active authority required")
	return ""
}

// requireOwner lets only the router's owner through, with its active key.
func requireOwner() {
	owner := sdk.GetEnvKey("contract.owner")
	if caller := activeUser(); owner == nil || caller != *owner {
		abortPermission("action must be performed by the contract owner")
	}
}

func payloadOf(payload *string) []byte {
	if payload == nil || *payload == "" {
		abortInput("payload required")
	}
	return []byte(*payload)
}

func checkJson(err error) {
	if err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrJson, err, "invalid payload"))
	}
}

// ---- the DAO's settings ----

// SetTokenBuild approves a token build for self-listing, or takes the approval
// back. Taking it back stops swaps and deposits of every token that ever ran it.
//
//go:wasmexport set_token_build
func SetTokenBuild(payload *string) *string {
	requireOwner()
	var p SetTokenBuildParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if !strings.HasPrefix(p.Build, tokenBuildStart) || len(p.Build) > 80 {
		abortInput("build must be written as contracts.info writes it: go:bafk...")
	}
	setFlag(keyTokenBuild+p.Build, p.Approved)
	sdk.Log("lst_build|b=" + p.Build + "|ok=" + flag(p.Approved))
	return nil
}

// SetBlockedNames puts tickers on the big-coin list or takes them off. A
// brand-new token cannot ask for a blocked name; a migrated HE token can, and
// waits for the DAO.
//
//go:wasmexport set_blocked_names
func SetBlockedNames(payload *string) *string {
	requireOwner()
	var p SetBlockedNamesParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if len(p.Names) == 0 || len(p.Names) > maxListedNames {
		abortInput("1 to 200 names per call")
	}
	for _, name := range p.Names {
		if !isValidTokenName(name) {
			abortInput("not a token name: " + logSafe(name))
		}
		setFlag(keyBlockedName+name, p.Blocked)
	}
	sdk.Log("lst_block|n=" + strings.Join(p.Names, ",") + "|on=" + flag(p.Blocked))
	return nil
}

// SetHeList names the HE list contract, once and for good: it says which names
// belong to a Hive Engine token.
//
//go:wasmexport set_he_list
func SetHeList(payload *string) *string {
	requireOwner()
	var p SetHeListParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	id := p.Contract
	if getStr(keyHeList) != "" {
		abortInput("the HE list contract is already set")
	}
	if sdk.VerifyAddress("contract:"+id) != "contract" || contractInfo(id).Build == "" {
		abortInput("not a contract: " + logSafe(id))
	}
	setStr(keyHeList, id)
	sdk.Log("lst_he|c=" + id)
	return nil
}

// SetListingOpen switches list_token and list_pool on or off. It does not touch
// what is already listed.
//
//go:wasmexport set_listing_open
func SetListingOpen(payload *string) *string {
	requireOwner()
	var p SetListingOpenParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if p.Open && getStr(keyHeList) == "" {
		// Without it nobody could tell a reserved name from a free one.
		ce.CustomAbort(ce.NewContractError(ce.ErrInitialization, "set the HE list contract first"))
	}
	setFlag(keyListingOpen, p.Open)
	sdk.Log("lst_open|on=" + flag(p.Open))
	return nil
}

func setFlag(key string, on bool) {
	if on {
		setStr(key, "1")
	} else {
		sdk.StateDeleteObject(key)
	}
}

func flag(on bool) string {
	if on {
		return "1"
	}
	return "0"
}

// ---- listing a token ----

// ListToken lists the caller's token. A finalized HE token goes live at once,
// unless its name is a big-coin ticker; every other token waits for
// approve_listing, and holds no name and takes no swap until then. An HE token can
// also be listed by the mover, see isMover.
//
//go:wasmexport list_token
func ListToken(payload *string) *string {
	caller := activeUser()
	assertOpen()
	var p ListTokenParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if isAsked(p) {
		if !strings.HasPrefix(p.Contract, caller+":") {
			abortPermission("only its owner can ask for a token")
		}
		if !plainText(p.Contract) {
			abortInput("what is asked for needs 1 to 280 plain characters, without '|'")
		}
		checkFree(p.Name)
		wait(p, caller)
		return nil
	}
	token, migrated := checkToken(p)
	mover := isMover(caller)
	if token.owner != caller && !(migrated && mover) {
		abortPermission("only the token's owner can list it")
	}
	blocked := getStr(keyBlockedName+p.Name) != ""
	if !blocked && (migrated || mover && getStr(keyApproved+p.Name) != "") {
		sdk.StateDeleteObject(keyApproved + p.Name)
		registerListed(p, token.decimals)
		return nil
	}
	if blocked && !migrated {
		abortInput("the name " + p.Name + " is on the big-coin list")
	}
	wait(p, caller)
	return nil
}

func wait(p ListTokenParams, caller string) {
	setStr(pendingKey(p), "1")
	sdk.StateDeleteObject(declinedKey(p))
	sdk.Log("lst_pend|n=" + p.Name + "|c=" + p.Contract + "|by=" + caller)
}

// isAsked: the token is not made yet.
func isAsked(p ListTokenParams) bool { return strings.HasPrefix(p.Contract, "hive:") }

// checkFree: a token that is still to be made can have this name.
func checkFree(name string) {
	switch {
	case !isValidTokenName(name):
		abortInput("token name must contain only lowercase ASCII letters and digits")
	case isAssetRegistered(name) || getStr(keyApproved+name) != "":
		abortInput("asset already registered")
	case getStr(keyBlockedName+name) != "":
		abortInput("the name " + name + " is on the big-coin list")
	case heState(heReservedKey+name) != "":
		abortInput("the name " + name + " is reserved for its Hive Engine token")
	}
}

// ApproveListing is the DAO's yes to a pending token, or to one it declined before.
// It names the contract too, so it cannot land on another token that asked for the
// same name.
//
//go:wasmexport approve_listing
func ApproveListing(payload *string) *string {
	requireOwner()
	var p ListTokenParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if isAsked(p) { // after a no the money went back, so there it takes a new list_token
		if getStr(pendingKey(p)) == "" {
			abortNotPending(p)
		}
		checkFree(p.Name)
		sdk.StateDeleteObject(pendingKey(p))
		setStr(keyApproved+p.Name, p.Contract)
		sdk.Log("lst_yes|n=" + p.Name + "|c=" + p.Contract)
		return nil
	}
	if getStr(pendingKey(p)) == "" && getStr(declinedKey(p)) == "" {
		abortNotPending(p)
	}
	token, _ := checkToken(p)
	sdk.StateDeleteObject(pendingKey(p))
	sdk.StateDeleteObject(declinedKey(p))
	registerListed(p, token.decimals)
	return nil
}

// DeclineListing is the DAO's no to a pending token, with the reason its owner reads.
// It is not for good: the owner can ask again, and the DAO can still approve. Who asked
// for a token that is not made yet can take that back here.
//
//go:wasmexport decline_listing
func DeclineListing(payload *string) *string {
	var p DeclineListingParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	if !strings.HasPrefix(p.Contract, activeUser()+":") {
		requireOwner()
	}
	if !plainText(p.Reason) {
		abortInput("the reason needs 1 to 280 plain characters, without '|'")
	}
	t := ListTokenParams{Name: p.Name, Contract: p.Contract}
	if getStr(pendingKey(t)) == "" {
		abortNotPending(t)
	}
	sdk.StateDeleteObject(pendingKey(t))
	setStr(declinedKey(t), p.Reason)
	sdk.Log("lst_no|n=" + p.Name + "|c=" + p.Contract + "|why=" + p.Reason)
	return nil
}

func abortNotPending(p ListTokenParams) {
	abortInput("no pending listing for " + logSafe(p.Name) + " by this contract")
}

// plainText: printable ASCII that cannot break a log line.
func plainText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' || s[i] == '|' {
			return false
		}
	}
	return len(s) > 0 && len(s) <= maxReason
}

// SuspendListing stops swaps and deposits of a self-listed token, or lets them
// run again. Withdrawals go on.
//
//go:wasmexport suspend_listing
func SuspendListing(payload *string) *string {
	requireOwner()
	var p SuspendListingParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	l, ok := getListing(p.Name)
	if !ok {
		abortInput("not a self-listed token: " + logSafe(p.Name))
	}
	l.live = !p.Suspended
	setListing(p.Name, l)
	sdk.Log("lst_susp|n=" + p.Name + "|on=" + flag(p.Suspended))
	return nil
}

func assertOpen() {
	if getStr(keyListingOpen) == "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInitialization, "listing is not open"))
	}
}

func pendingKey(p ListTokenParams) string { return keyPending + p.Name + "-" + p.Contract }

func declinedKey(p ListTokenParams) string { return keyDeclined + p.Name + "-" + p.Contract }

type tokenFacts struct {
	owner    string
	decimals int
}

// heState reads the HE list contract.
func heState(key string) string {
	if v := sdk.ContractStateGet(getStr(keyHeList), key); v != nil {
		return *v
	}
	return ""
}

// isMover: the account the DAO named on the HE list contract to carry out what the
// issuers of HE tokens asked for there.
func isMover(caller string) bool {
	m := heState(heMoverKey)
	return m != "" && caller == "hive:"+m
}

// checkToken is every check a token must pass to be registered, at list_token
// and again at approve_listing. migrated: the name belongs to an HE token and
// this contract is the one that took it over.
func checkToken(p ListTokenParams) (token tokenFacts, migrated bool) {
	if !isValidTokenName(p.Name) {
		abortInput("token name must contain only lowercase ASCII letters and digits")
	}
	if isAssetRegistered(p.Name) {
		abortInput("asset already registered")
	}
	assertTokenBuilds(p.Contract)

	// The state below was written by approved builds only.
	read := func(key string) string {
		if v := sdk.ContractStateGet(p.Contract, key); v != nil {
			return *v
		}
		return ""
	}
	if read("isInit") == "" {
		abortInput("the token is not initialized")
	}
	if m := read(tokenMigrateKey); m != "" && m != migrationLive {
		abortInput("the token's migration is not finished")
	}
	// Same length too: two letters outside ASCII also become 'k' and 'i' in lowercase.
	if symbol := read("token_symbol"); len(symbol) != len(p.Name) || strings.ToLower(symbol) != p.Name {
		abortInput("the name must be the token's symbol in lowercase, which is " + logSafe(strings.ToLower(symbol)))
	}
	if d := read("token_decimals"); d != "" {
		token.decimals = int(d[0])
	}
	if token.decimals > 18 {
		abortInput("a token has at most 18 decimals")
	}
	token.owner = read("owner")

	if heState(heReservedKey+p.Name) != "" {
		if heState(heFinalizedKey+p.Name) != p.Contract {
			abortInput("the name " + p.Name + " is reserved for its Hive Engine token")
		}
		migrated = true
	}
	return token, migrated
}

// registerListed writes the token into the registry every swap reads. The
// comma-joined token list (updateTokensList) is left alone: it is rewritten whole
// on each entry, so open listing would price itself out near a thousand names.
func registerListed(p ListTokenParams, decimals int) {
	info, err := tinyjson.Marshal(types.TokenInfo{MappingContract: p.Contract, Chain: chainMAGI, Decimals: decimals})
	if err != nil {
		ce.CustomAbort(ce.NewContractError(ce.ErrJson, "error marshaling token info"))
	}
	setStr(assetKey(p.Name), string(info))
	updateChainsList(chainMAGI)
	setListing(p.Name, listing{live: true, contract: p.Contract})
	sdk.Log("lst_live|n=" + p.Name + "|c=" + p.Contract)
}

// ---- listing a pool ----

// ListPool registers the HBD pool of the caller's self-listed token, or of an HE token
// when the caller is the mover. There is nothing to approve: every condition is read
// from the chain. The pool may be empty.
//
//go:wasmexport list_pool
func ListPool(payload *string) *string {
	caller := activeUser()
	assertOpen()
	var p ListPoolParams
	checkJson(tinyjson.Unmarshal(payloadOf(payload), &p))
	l, ok := getListing(p.Token)
	if !ok {
		abortInput("not a self-listed token: " + logSafe(p.Token))
	}
	owner := sdk.ContractStateGet(l.contract, "owner")
	byOwner := owner != nil && *owner == caller
	if !byOwner && !(heState(heFinalizedKey+p.Token) == l.contract && isMover(caller)) {
		abortPermission("only the token's owner can list its pool")
	}
	assertListingLive(p.Token, l)

	hbd := sdk.AssetHbd.String()
	a0, a1 := hbd, p.Token
	if a0 > a1 {
		a0, a1 = a1, a0
	}
	key := poolKeyForAssets(a0, a1)
	if getStr(key) != "" {
		abortInput("pool already registered for " + a0 + "-" + a1)
	}

	assertPoolBuilds(p.Pool)
	read := func(key string) string {
		if v := sdk.ContractStateGet(p.Pool, key); v != nil {
			return *v
		}
		return ""
	}
	mapping := func(asset string) string {
		if asset == hbd {
			return ""
		}
		return l.contract
	}
	switch {
	case read(types.KeyMigrateVer) == "":
		abortInput("the pool is not initialized")
	case read(types.KeyAsset0Name) != a0 || read(types.KeyAsset1Name) != a1:
		abortInput("the pool must hold exactly " + a0 + " and " + a1)
	case read(types.KeyAsset0Mapping) != mapping(a0) || read(types.KeyAsset1Mapping) != mapping(a1):
		abortInput("the pool holds another token contract than the listed one")
	case read(types.KeyRouter) != sdk.GetEnv().ContractId:
		abortInput("the pool belongs to another router")
	case !byOwner && read(types.KeyFee) != string([]byte{types.DefaultBaseFeeBps}): // a pool's fee is for good
		abortInput("only the token's owner can list a pool with another fee")
	case read(types.KeyCurve) != "":
		abortInput("a self-listed pool cannot be a stable pool")
	}

	setStr(key, p.Pool)
	l.pool = p.Pool
	setListing(p.Token, l)
	sdk.Log("reg_pool|a0=" + a0 + "|a1=" + a1 + "|pool=" + p.Pool)
	return nil
}

// ---- the check on every swap and deposit ----

// assertListingOpen stops a swap or deposit through poolId while one of the given
// assets is a self-listed token that is suspended or whose code, or whose pool's
// code, is not approved in every version, queued ones included. It reports
// whether poolId is a self-listed pool. Assets the DAO registered pass untouched.
func assertListingOpen(poolId string, assets ...string) (selfListed bool) {
	for _, asset := range assets {
		if asset == sdk.AssetHbd.String() || asset == sdk.AssetHive.String() {
			continue
		}
		l, ok := getListing(asset)
		if !ok {
			continue
		}
		assertListingLive(asset, l)
		if l.pool == poolId {
			assertPoolBuilds(poolId)
			selfListed = true
		}
	}
	return selfListed
}

func assertListingLive(name string, l listing) {
	if !l.live {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, name+" is suspended: withdrawals only"))
	}
	assertTokenBuilds(l.contract)
}

// contractInfo is the node's record of a contract, empty when there is none.
func contractInfo(id string) (info ContractInfo) {
	raw := sdk.ContractInfo(id)
	if raw == "" {
		return info
	}
	if err := tinyjson.Unmarshal([]byte(raw), &info); err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrJson, err, "contracts.info"))
	}
	return info
}

// assertTokenBuilds: every build the token contract ever had or has queued is an
// approved token build. No contract has no builds, and is refused.
func assertTokenBuilds(id string) {
	builds := contractInfo(id).AllBuilds
	ok := len(builds) > 0
	for _, b := range builds {
		ok = ok && getStr(keyTokenBuild+b) != ""
	}
	if !ok {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction,
			"token contract "+logSafe(id)+" has code that is not approved, running, past or queued"))
	}
}

// assertPoolBuilds: the pool may charge the swap fee now, and every build it ever
// had or has queued is a pool build the node approved.
func assertPoolBuilds(id string) {
	if info := contractInfo(id); !info.FeeGate || !info.AllFeeOk {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction,
			"pool contract "+logSafe(id)+" has code that is not approved, running, past or queued"))
	}
}

// assertMinLpOut refuses a deposit into a self-listed pool that does not say how
// little LP it accepts. Such a pool starts empty and anyone can be first: with a
// speck at a wrong price in it, an unguarded deposit is trimmed to that price and
// swapped away (measured: 99.8% of it).
func assertMinLpOut(minLpOut string) {
	if n, ok := new(big.Int).SetString(minLpOut, 10); !ok || n.Sign() <= 0 {
		abortInput("a deposit into this pool needs min_lp_out")
	}
}
