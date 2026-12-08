package main

import (
	"math/big"
	"strconv"
	"strings"

	"github.com/vsc-eco/dex-contracts/contracts/asset"
	"github.com/vsc-eco/dex-contracts/contracts/types"
	"github.com/vsc-eco/dex-contracts/sdk"

	ce "github.com/vsc-eco/dex-contracts/contracterrors"

	tinyjson "github.com/CosmWasm/tinyjson"
)

func main() {}

// Contract initialization
// Payload: JSON with pool parameters
// {"asset0": "HBD", "asset1": "HIVE", "fee_bps": 8}
//
//go:wasmexport init
func Init(payload *string) *string {
	// Owner-only: prevents anyone but the deployer from invoking init as a
	// regular transaction. The runtime exposes `init` like any other export,
	// so without this check a fresh transaction can re-enter Init and zero
	// reserves.
	env := sdk.GetEnv()
	ownerPtr := sdk.GetEnvKey("contract.owner")
	if ownerPtr == nil || env.Caller.String() != *ownerPtr {
		ce.CustomAbort(ce.NewContractError(ce.ErrNoPermission, "owner only"))
	}

	// Idempotency guard: KeyMigrateVer is set at the end of a successful Init
	// (and by Migrate). A non-empty value means the pool is already
	// initialized, so re-running would clobber live reserves and LP supply.
	if getStr(types.KeyMigrateVer) != "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInitialization, "pool already initialized"))
	}

	if payload == nil {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "payload required"))
	}

	var params types.InitParams
	if err := tinyjson.Unmarshal([]byte(*payload), &params); err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrJson, err))
	}

	// Normalize to lowercase
	params.Asset0 = strings.ToLower(params.Asset0)
	params.Asset1 = strings.ToLower(params.Asset1)

	// Validate assets are different
	if params.Asset0 == params.Asset1 {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "assets must be different"))
	}

	// Enforce alphabetical ordering: asset0 < asset1
	if params.Asset0 > params.Asset1 {
		params.Asset0, params.Asset1 = params.Asset1, params.Asset0
		params.Asset0MappingContract, params.Asset1MappingContract = params.Asset1MappingContract, params.Asset0MappingContract
		params.Decimals0, params.Decimals1 = params.Decimals1, params.Decimals0
	}

	if params.Asset0MappingContract != "" && sdk.VerifyAddress("contract:"+params.Asset0MappingContract) != "contract" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "asset0_mapping_contract must be a valid contract ID"))
	}
	if params.Asset1MappingContract != "" && sdk.VerifyAddress("contract:"+params.Asset1MappingContract) != "contract" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "asset1_mapping_contract must be a valid contract ID"))
	}

	if _, err := asset.NewAsset(params.Asset0, params.Asset0MappingContract); err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrInput, err, "invalid asset0"))
	}
	if _, err := asset.NewAsset(params.Asset1, params.Asset1MappingContract); err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrInput, err, "invalid asset1"))
	}

	// Default fee if not specified
	if params.FeeBps == 0 {
		params.FeeBps = types.DefaultBaseFeeBps
	}
	if params.FeeBps > 10000 {
		ce.CustomAbort(
			ce.NewContractError(
				ce.ErrInput,
				"fee bps must not exceed 10000 got "+strconv.FormatUint(params.FeeBps, 10),
			),
		)
	}

	// StableSwap pool: A and both decimals, fixed for the pool's life.
	if params.Curve != "" {
		if params.Curve != types.CurveStable {
			ce.CustomAbort(ce.NewContractError(ce.ErrInput, "curve must be empty or \"stable\""))
		}
		if params.Amp < 1 || params.Amp > uint64(StableMaxAmp) {
			ce.CustomAbort(ce.NewContractError(ce.ErrInput, "amp must be 1.."+strconv.FormatInt(StableMaxAmp, 10)))
		}
		if params.Decimals0 == nil || params.Decimals1 == nil ||
			*params.Decimals0 > StablePrecisionDecimals || *params.Decimals1 > StablePrecisionDecimals {
			ce.CustomAbort(ce.NewContractError(ce.ErrInput, "a stable pool needs decimals0 and decimals1, each 0..18"))
		}
	}

	// Initialize pool state (already lowercased and alphabetically ordered above)
	setStr(types.KeyAsset0Name, params.Asset0)
	setStr(types.KeyAsset1Name, params.Asset1)
	setStr(types.KeyAsset0Mapping, params.Asset0MappingContract)
	setStr(types.KeyAsset1Mapping, params.Asset1MappingContract)
	setReserve0(big.NewInt(0))
	setReserve1(big.NewInt(0))
	setFee(big.NewInt(int64(params.FeeBps)))
	setTotalLp(big.NewInt(0))
	setBigInt(types.KeySystemFee0, big.NewInt(0))
	setBigInt(types.KeySystemFee1, big.NewInt(0))
	setTimestamp(types.KeyFeeLastClaim, sdk.GetEnv().Timestamp)
	if params.RouterContract == "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "router_contract is required"))
	}
	if sdk.VerifyAddress("contract:"+params.RouterContract) != "contract" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "router_contract must be a valid contract ID"))
	}
	setStr(types.KeyRouter, params.RouterContract)
	if params.Curve == types.CurveStable {
		setStr(types.KeyCurve, types.CurveStable)
		setStr(types.KeyAmp, strconv.FormatUint(params.Amp, 10))
		setStr(types.KeyDecimals0, strconv.FormatUint(*params.Decimals0, 10))
		setStr(types.KeyDecimals1, strconv.FormatUint(*params.Decimals1, 10))
	}
	setStr(types.KeyMigrateVer, "5")

	sdk.Log(logPoolInit(params.Asset0, params.Asset1, params.FeeBps))

	return nil
}

// Swap tokens in this pool
// Payload: JSON with swap parameters
// {"asset_in": "HBD", "amount_in": 1000000, "asset_out": "HIVE", "min_amount_out": 900000, "recipient": "user123"}
//
//go:wasmexport swap
func Swap(payload *string) *string {
	if payload == nil {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "payload required"),
		)
	}

	var params types.SwapParams
	if err := tinyjson.Unmarshal([]byte(*payload), &params); err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrInput, err, "invalid payload"),
		)
	}

	// Validate required fields
	if params.AssetIn == "" || params.AssetOut == "" || params.To == "" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "asset_in, asset_out, and recipient are required"),
		)
	}
	if sdk.VerifyAddress(params.To) == "unknown" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "to address ["+params.To+"] invalid"),
		)
	}

	params.AssetIn = strings.ToLower(params.AssetIn)
	params.AssetOut = strings.ToLower(params.AssetOut)

	// Use cached asset names for direction check (avoids JSON unmarshal)
	asset0Name := getStr(types.KeyAsset0Name)
	asset1Name := getStr(types.KeyAsset1Name)

	feeBps := getFee()

	// Determine swap direction using cached names. The network-share bucket
	// always sits on the OUTPUT side (the pendulum SDK denominates fees in
	// the output asset), so the fee key follows the output reserve.
	var networkShareKey string
	var rInKey, rOutKey string
	var inputIsAsset0 bool

	if asset0Name == params.AssetIn && asset1Name == params.AssetOut {
		inputIsAsset0 = true
		networkShareKey = types.KeySystemFee1
		rInKey = types.KeyReserve0
		rOutKey = types.KeyReserve1
	} else if asset1Name == params.AssetIn && asset0Name == params.AssetOut {
		inputIsAsset0 = false
		networkShareKey = types.KeySystemFee0
		rInKey = types.KeyReserve1
		rOutKey = types.KeyReserve0
	} else {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInitialization, "invalid asset pair for pool want "+asset0Name+"-"+asset1Name+" got "+params.AssetIn+"-"+params.AssetOut),
		)
	}

	// Only parse full asset objects when needed for transfers
	asset0, err := getAsset0()
	if err != nil {
		ce.CustomAbort(ce.NewContractError(ce.ErrInitialization, "asset0 not found"))
	}
	asset1, err := getAsset1()
	if err != nil {
		ce.CustomAbort(ce.NewContractError(ce.ErrInitialization, "asset1 not found"))
	}

	var inputAsset, outputAsset asset.Asset
	if inputIsAsset0 {
		inputAsset = asset0
		outputAsset = asset1
	} else {
		inputAsset = asset1
		outputAsset = asset0
	}

	rIn := getBigInt(rInKey)
	rOut := getBigInt(rOutKey)

	if rIn.Sign() == 0 || rOut.Sign() == 0 {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrTransaction, "pool has zero reserves"),
		)
	}
	maxSwap := new(big.Int).Div(rIn, big.NewInt(2))

	amountIn, ok := new(big.Int).SetString(params.AmountIn, 10)
	if !ok || amountIn.Sign() <= 0 {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid input amount"),
		)
	}
	if amountIn.Cmp(maxSwap) > 0 {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrTransaction, "amount exceeds input asset liquidity / 2", "swap too large"),
		)
	}

	// Delegate fee math to the pendulum SDK. The contract no longer pre-computes
	// the gross output, base fee, CLP fee, or stabilizer surplus — pass raw
	// reserves and amount in, and the SDK returns the final user output, the
	// post-swap reserves (including the secondary-hop adjustment for non-HBD
	// outputs), and the network-share credit on the output side.
	//
	// `exacerbates` is a hint for the stabilizer push direction; we pass the
	// conservative `true` here. The SDK-side check is still authoritative.
	pendulumIn := types.PendulumSwapFeeInput{
		AssetIn:  params.AssetIn,
		AssetOut: params.AssetOut,
		X:        amountIn.String(),
		XReserve: rIn.String(),
		YReserve: rOut.String(),
	}
	// StableSwap pool: hand the node the pool's own curve parameters (it
	// prices on the curve only when they equal the network's listing).
	stable := loadStablePool(inputIsAsset0)
	if stable != nil {
		pendulumIn.Curve = types.CurveStable
		pendulumIn.Amp = strconv.FormatInt(stable.amp, 10)
		pendulumIn.DecIn = strconv.FormatUint(uint64(stable.decIn), 10)
		pendulumIn.DecOut = strconv.FormatUint(uint64(stable.decOut), 10)
	}
	pendulumInJSON, err := tinyjson.Marshal(&pendulumIn)
	if err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrJson, err, "failed to encode pendulum input"))
	}
	pendulumOutJSON := sdk.PendulumApplySwapFees(string(pendulumInJSON))

	var pendulumOut types.PendulumSwapFeeOutput
	if err := tinyjson.Unmarshal([]byte(pendulumOutJSON), &pendulumOut); err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrJson, err, "failed to decode pendulum output"))
	}

	amountOut, ok := new(big.Int).SetString(pendulumOut.UserOutput, 10)
	if !ok || amountOut.Sign() <= 0 {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid user_output"))
	}
	newRIn, ok := new(big.Int).SetString(pendulumOut.NewXReserve, 10)
	if !ok {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid new_x_reserve"))
	}
	newROut, ok := new(big.Int).SetString(pendulumOut.NewYReserve, 10)
	if !ok {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid new_y_reserve"))
	}
	networkCredit, ok := new(big.Int).SetString(pendulumOut.NetworkCreditOutput, 10)
	if !ok {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid network_credit_output"))
	}

	// DX-H2 / DX-H7: the pendulum applier runs in consensus; a compromised host
	// (the CRIT-3 cartel) could hand back corrupt reserves. setBigInt stores the
	// big.Int MAGNITUDE (sign dropped), so a NEGATIVE NewYReserve would be silently
	// persisted as its positive value, corrupting the pool (DX-H2). And nothing
	// stopped the host from collapsing the constant product — e.g. returning 1/1 —
	// which mis-prices the pool and lets the next swapper drain it (DX-H7). Enforce
	// contract-side post-conditions the host cannot lie past.
	//
	// DX-H2: reserves must be strictly positive and the network credit non-negative.
	if newRIn.Sign() <= 0 || newROut.Sign() <= 0 {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned a non-positive reserve"))
	}
	if networkCredit.Sign() < 0 {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned a negative network credit"))
	}
	// DX-H7: the input reserve must not shrink (the input is added to it), and the
	// output reserve must stay at or above the constant-product floor
	// floor(rIn*rOut/(rIn+amountIn)) — the most the pool can pay out for this input.
	// Both hold for every honest swap (fees only retain value in the pool) and
	// reject a host trying to collapse k (e.g. returning 1/1 reserves).
	if newRIn.Cmp(rIn) < 0 {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "input reserve decreased (constant-product violation)"))
	}
	if stable == nil {
		cpmmFloor := new(big.Int).Div(new(big.Int).Mul(rIn, rOut), new(big.Int).Add(rIn, amountIn))
		if newROut.Cmp(cpmmFloor) < 0 {
			ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "output reserve below constant-product floor (k collapse)"))
		}
	} else if pendulumOut.Curve != types.CurveStable {
		// The pool trades only on its curve. A node that priced it on the
		// constant product (curve not yet active, pool not listed) is refused
		// rather than accepted on the weaker floor. The stable floor itself is
		// checked on the reserves stored below.
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "stable pool: the node did not price the swap on the stable curve"))
	}
	// DX-H7: bounding the reserves alone is necessary but NOT sufficient — the
	// payout is a separate host-controlled value. Nothing above ties user_output
	// to the reserve delta, so a host could return plausible reserves (input
	// grown, output at the floor) yet an inflated user_output and drain the pool
	// (proven: user_output 500_000 on a swap whose honest output is ~9_800 stored
	// reserves that passed every check while paying out 50× the reserve drop).
	// The pool can release at most what leaves the output reserve, so cap the
	// payout there. Use the RAW newROut (pre DX-H1 network-credit subtraction):
	//   non-HBD output: rOut - newROut == user_output            (exact)
	//   HBD output:     rOut - newROut == user_output + nodeShare (slack)
	// so every honest swap satisfies user_output <= rOut - newROut.
	if amountOut.Cmp(new(big.Int).Sub(rOut, newROut)) > 0 {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "user output exceeds output reserve decrease"))
	}

	// DX-L38 — dust-fee floor. For a dust input the pendulum's integer fee math
	// floors every bucket to zero (lp/ns/nc all 0) while still returning a
	// positive user output, so the swap pays NO protocol fee. We do NOT reject
	// the swap and we do NOT change happy-path math: when the pendulum already
	// returned a non-zero fee bucket this branch is skipped entirely. Only when
	// ALL output-side fee buckets are zero yet the swap produced output do we
	// charge the rounded-up minimum fee of 1 base unit, taken from the user's
	// output slice and credited to the output-side network-share bucket — the
	// same destination network_credit_output already flows into. The net effect
	// on the output reserve is zero (see the newROut offset below, which cancels
	// DX-H1's downstream network-credit subtraction), so AMM conservation is
	// preserved. Requires amountOut > 1 so the user still receives a positive
	// output after the 1-unit fee; an amountOut of exactly 1 is an irreducible
	// rounding floor with no fee extractable without zeroing the user, so it is
	// left as-is.
	lpShare, lpOK := new(big.Int).SetString(pendulumOut.LpShareOutput, 10)
	if !lpOK {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid lp_share_output"))
	}
	nodeShare, nodeOK := new(big.Int).SetString(pendulumOut.NodeShareOutput, 10)
	if !nodeOK {
		ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "pendulum returned invalid node_share_output"))
	}
	if lpShare.Sign() == 0 && nodeShare.Sign() == 0 && networkCredit.Sign() == 0 &&
		amountOut.Cmp(big.NewInt(1)) > 0 {
		one := big.NewInt(1)
		amountOut.Sub(amountOut, one)
		networkCredit.Add(networkCredit, one)
		// DX-H1 subtracts networkCredit from the output reserve downstream
		// (newROut -= networkCredit). Pre-add the same unit here so the dust fee
		// is funded ONLY from the user's output slice, not the reserve — keeping
		// newROut at its honest-path value and preserving the invariant
		// balance == reserve + systemFee. Without this offset the unit is removed
		// twice (once from the user, once from the reserve), leaking 1 base unit
		// per dust swap.
		newROut.Add(newROut, one)
		// Keep the indexer receipt consistent with what was actually credited.
		pendulumOut.NetworkCreditOutput = networkCredit.String()
	}

	maybeEnv := types.MaybeEnv{}

	if sdk.VerifyAddress(params.From) == "unknown" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "from address ["+params.From+"] invalid"))
	}
	from := sdk.Address(params.From)

	// SECURITY: Only trust PreDeposited from the authorized Router contract.
	// A direct call with PreDeposited=true would skip the deposit and drain the pool.
	if params.PreDeposited {
		env := sdk.GetEnv()
		routerId := getStr(types.KeyRouter)
		if routerId == "" || env.Caller.String() != "contract:"+routerId {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrNoPermission, "PreDeposited only allowed from the authorized Router"),
			)
		}
	}
	if !params.PreDeposited {
		if err := inputAsset.DrawAssetFrom(amountIn, from, maybeEnv); err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "failed to draw input asset"))
		}
	}

	// Handle referral fees (calculate before state updates)
	var refOut *big.Int
	if params.Beneficiary != nil && params.RefBps != nil {
		if sdk.VerifyAddress(*params.Beneficiary) == "unknown" {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrInput, "beneficiary address ["+*params.Beneficiary+"] invalid"),
			)
		}
		if *params.RefBps > 10000 {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrInput, "ref bps ["+strconv.FormatUint(*params.RefBps, 10)+"] > 10000"),
			)
		}
		refOut = new(big.Int).Set(amountOut)
		refOut.Mul(refOut, new(big.Int).SetUint64(*params.RefBps))
		refOut.Div(refOut, big.NewInt(10000))
		if refOut.Sign() == 1 {
			if refOut.Cmp(amountOut) > 0 {
				refOut.Set(amountOut)
			}
			amountOut.Sub(amountOut, refOut)
		} else {
			refOut = nil
		}
	}

	// Apply slippage protection AFTER referral deduction so min_amount_out
	// reflects what the user actually receives.
	if params.MinAmountOut != nil {
		minOut, ok := new(big.Int).SetString(*params.MinAmountOut, 10)
		if !ok {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrInput, "invalid minimum amount out"),
			)
		}
		if amountOut.Cmp(minOut) < 0 {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrTransaction, "slippage tolerance exceeded"),
			)
		}
	}

	// --- EFFECTS: update reserves BEFORE external transfers (reentrancy protection) ---
	// Reserves come straight from the pendulum SDK, which folds the LP-RETAINED
	// portion of the fees into them but leaves the NETWORK-share credit inside the
	// output reserve too ("fees stay in pool implicitly", applier.go:260 —
	// newY = yReserve - userOutput, network credit not subtracted).
	if networkCredit.Sign() == 1 {
		currentShare := getBigInt(networkShareKey)
		currentShare.Add(currentShare, networkCredit)
		setBigInt(networkShareKey, currentShare)
		// DX-H1: the network credit is now accrued to the claimable system-fee
		// bucket, so it must be REMOVED from the output reserve — otherwise the
		// same tokens are counted twice (once as LP-backed reserve, once as
		// owner-claimable fee). claim_fees later pays the fee out without touching
		// reserves, so leaving it in the reserve overstates pool liquidity and
		// strands the last LP. Subtracting it keeps the invariant
		// balance == reserve + systemFee exactly (conservation verified for both
		// the HBD-output and secondary-hop branches of the applier).
		newROut = new(big.Int).Sub(newROut, networkCredit)
		if newROut.Sign() < 0 {
			ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "network credit exceeds output reserve"))
		}
	}
	// DX-H7 for a StableSwap pool: the reserves stored must sit on or above
	// the pre-swap invariant (the most the curve pays for this input), the
	// stable analogue of the constant-product floor, which would refuse every
	// honest stable swap larger than dust.
	if stable != nil {
		floor, err := StableFloorY(newRIn, rIn, rOut, stable.rateIn, stable.rateOut, stable.amp)
		if err != nil {
			ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "stable pool: "+err.Error()))
		}
		if new(big.Int).Mul(newROut, stable.rateOut).Cmp(floor) < 0 {
			ce.CustomAbort(ce.NewContractError(ce.ErrTransaction, "output reserve below the stable curve floor"))
		}
	}
	setBigInt(rInKey, newRIn)
	setBigInt(rOutKey, newROut)

	// --- INTERACTIONS: external transfers after state is finalized ---
	if refOut != nil && refOut.Sign() == 1 {
		err := outputAsset.TransferAsset(*params.Beneficiary, refOut)
		if err != nil {
			ce.CustomAbort(
				ce.WrapContractError(ce.ErrInitialization, err, "error transferring beneficiary asset out"),
			)
		}
	}
	if err := outputAsset.TransferAsset(params.To, amountOut); err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrTransaction, err, "error transferring output asset"),
		)
	}

	// Receipt event for indexers — surfaces stabilizer multiplier, geometry
	// snapshot, node bucket credit and the network-share credit applied here.
	sdk.Log(logPendulumSwap(params.AssetOut, &pendulumOut))
	sdk.Log(logSwap(params.AssetIn, params.AssetOut, amountIn, amountOut, params.To))

	// Return swap result — use cached names and local reserve values
	// to avoid redundant state reads.
	var resultR0, resultR1 string
	if inputIsAsset0 {
		resultR0 = newRIn.String()
		resultR1 = newROut.String()
	} else {
		resultR0 = newROut.String()
		resultR1 = newRIn.String()
	}
	result := types.SwapResult{
		AmountOut: amountOut.String(),
		PoolState: types.PoolInfo{
			Asset0:   asset0Name,
			Asset1:   asset1Name,
			Reserve0: resultR0,
			Reserve1: resultR1,
			Fee:      feeBps.Uint64(),
			TotalLp:  getTotalLp().String(),
		},
	}

	resultBytes, err := tinyjson.Marshal(&result)
	if err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrJson, err, "failed to serialize output"),
		)
	}

	resultStr := string(resultBytes)
	return &resultStr
}

// Add liquidity to the pool
// Payload: JSON with deposit parameters
// {"amount0": 1000000, "amount1": 1000000, "recipient": "user123"}
//
//go:wasmexport add_liquidity
func AddLiquidity(payload *string) *string {
	if payload == nil {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "payload required"),
		)
	}

	var params types.AddLiquidityParams
	if err := tinyjson.Unmarshal([]byte(*payload), &params); err != nil {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid payload"),
		)
	}

	amt0, ok := new(big.Int).SetString(params.Amount0, 10)
	if !ok {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid amount0"),
		)
	}
	amt1, ok := new(big.Int).SetString(params.Amount1, 10)
	if !ok {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid amount1"),
		)
	}

	if amt0.Sign() <= 0 || amt1.Sign() <= 0 || params.Recipient == "" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "positive amount0, amount1, and recipient are required"),
		)
	}
	if sdk.VerifyAddress(params.Recipient) == "unknown" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "recipient address ["+params.Recipient+"] invalid"),
		)
	}

	return executeAddLiquidity(amt0, amt1, params.Recipient, params)
}

// Remove liquidity from the pool
// Payload: JSON with withdrawal parameters
// {"lp_amount": 500000, "recipient": "user123"}
//
//go:wasmexport remove_liquidity
func RemoveLiquidity(payload *string) *string {
	if payload == nil {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "payload required"),
		)
	}

	var params types.RemoveLiquidityParams
	if err := tinyjson.Unmarshal([]byte(*payload), &params); err != nil {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid payload"),
		)
	}

	lpAmt, ok := new(big.Int).SetString(params.LpAmount, 10)
	if !ok {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "invalid lp amount"),
		)
	}

	if lpAmt.Sign() <= 0 || params.Recipient == "" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "positive lp_amount and recipient are required"),
		)
	}
	if sdk.VerifyAddress(params.Recipient) == "unknown" {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrInput, "recipient address ["+params.Recipient+"] invalid"),
		)
	}

	return executeRemoveLiquidity(lpAmt, params.Recipient)
}

// Execute add liquidity operation
func executeAddLiquidity(amt0, amt1 *big.Int, provider string, params types.AddLiquidityParams) *string {
	asset0, err := getAsset0()
	if err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrInitialization, err, "pool not initialized"))
	}
	asset1, err := getAsset1()
	if err != nil {
		ce.CustomAbort(ce.WrapContractError(ce.ErrInitialization, err, "pool not initialized"))
	}

	maybeEnv := types.MaybeEnv{}

	// SECURITY: Only trust PreDeposited flags from the authorized Router.
	if params.PreDeposited0 || params.PreDeposited1 {
		env := maybeEnv.UseEnv()
		routerId := getStr(types.KeyRouter)
		if routerId == "" || env.Caller.String() != "contract:"+routerId {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrNoPermission, "PreDeposited only allowed from the authorized Router"),
			)
		}
	}
	// Draw each asset independently — skip if pre-deposited by Router.
	if amt0.Sign() == 1 && !params.PreDeposited0 {
		if err := asset0.DrawAssetFrom(amt0, maybeEnv.UseEnv().Caller, maybeEnv); err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "failed to draw asset0"))
		}
	}
	if amt1.Sign() == 1 && !params.PreDeposited1 {
		if err := asset1.DrawAssetFrom(amt1, maybeEnv.UseEnv().Caller, maybeEnv); err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "failed to draw asset1"))
		}
	}

	// Update reserves and mint LP
	r0 := getReserve0()
	r1 := getReserve1()
	totalLP := getTotalLp()

	minted := new(big.Int)
	if totalLP.Sign() == 0 {
		// Geometric mean: sqrt(amt0 * amt1) using big.Int
		product := new(big.Int).Mul(amt0, amt1)
		minted = new(big.Int).Sqrt(product)
	} else {
		// Proportional minting: min(amt0 * totalLP / r0, amt1 * totalLP / r1)
		m0 := new(big.Int).Mul(amt0, totalLP)
		m0.Div(m0, r0)

		m1 := new(big.Int).Mul(amt1, totalLP)
		m1.Div(m1, r1)

		minted = m0
		if m1.Cmp(m0) < 0 {
			minted = m1
		}
	}
	contractAssert(minted.Sign() == 1)

	// Slippage protection: reject if the LP minted is below the caller's
	// minimum. Empty/absent MinLpOut keeps the legacy (no-check) behavior.
	if params.MinLpOut != "" {
		minLpOut, ok := new(big.Int).SetString(params.MinLpOut, 10)
		if !ok {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrInput, "invalid min_lp_out"),
			)
		}
		if minted.Cmp(minLpOut) < 0 {
			ce.CustomAbort(
				ce.NewContractError(ce.ErrTransaction, "insufficient LP minted: slippage"),
			)
		}
	}

	// Reuse big.Int objects to avoid extra allocations
	r0.Add(r0, amt0)
	r1.Add(r1, amt1)
	totalLP.Add(totalLP, minted)
	setReserve0(r0)
	setReserve1(r1)
	setTotalLp(totalLP)

	// Mint LP tokens to provider
	providerAddr := sdk.Address(provider)
	currentLP := getLp(providerAddr.String())
	newLP := new(big.Int).Add(currentLP, minted)
	setLp(providerAddr.String(), newLP)

	sdk.Log(logAddLiquidity(providerAddr.String(), amt0, amt1, minted))

	return nil
}

// Execute remove liquidity operation
func executeRemoveLiquidity(lpAmount *big.Int, provider string) *string {
	providerAddr := sdk.Address(provider)

	// Only the LP owner, the authorized router, or system can remove liquidity.
	env := sdk.GetEnv()
	routerId := getStr(types.KeyRouter)
	isRouter := routerId != "" && env.Caller.String() == "contract:"+routerId
	if env.Caller.String() != providerAddr.String() && !isRouter {
		ce.CustomAbort(ce.NewContractError(ce.ErrNoPermission, "caller is not the LP owner"))
	}

	userLP := getLp(providerAddr.String())
	totalLP := getTotalLp()

	contractAssert(lpAmount.Sign() == 1 && lpAmount.Cmp(userLP) <= 0 && lpAmount.Cmp(totalLP) <= 0)

	r0 := getReserve0()
	r1 := getReserve1()

	// amt = reserve * lpAmount / totalLP  (big.Int to avoid overflow)
	amt0 := new(big.Int).Mul(r0, lpAmount)
	amt0.Div(amt0, totalLP)

	amt1 := new(big.Int).Mul(r1, lpAmount)
	amt1.Div(amt1, totalLP)

	// newR0 = r0 - amt0
	newR0 := new(big.Int).Sub(r0, amt0)
	newR1 := new(big.Int).Sub(r1, amt1)
	newUserLP := new(big.Int).Sub(userLP, lpAmount)
	newTotalLP := new(big.Int).Sub(totalLP, lpAmount)

	if newR0.Sign() < 0 || newR1.Sign() < 0 || newUserLP.Sign() < 0 || newTotalLP.Sign() < 0 {
		ce.CustomAbort(
			ce.NewContractError(ce.ErrArithmetic, "underflow in remove liquidity"),
		)
	}

	setLp(providerAddr.String(), newUserLP)
	setTotalLp(newTotalLP)
	setReserve0(newR0)
	setReserve1(newR1)

	// Transfer assets out
	asset0, err := getAsset0()
	if err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrStateAccess, err, "error retrieving asset0"),
		)
	}
	asset1, err := getAsset1()
	if err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrStateAccess, err, "error retrieving asset1"),
		)
	}
	if amt0.Sign() == 1 {
		if err := asset0.TransferAsset(provider, amt0); err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "error transferring asset0 to provider"))
		}
	}
	if amt1.Sign() == 1 {
		if err := asset1.TransferAsset(provider, amt1); err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "error transferring asset1 to provider"))
		}
	}

	sdk.Log(logRemoveLiquidity(providerAddr.String(), amt0, amt1, lpAmount))

	return nil
}

// Query pool information
//
//go:wasmexport get_pool
func GetPool(_ *string) *string {
	// Use cached names — avoids JSON unmarshal of full asset objects
	poolInfo := types.PoolInfo{
		Asset0:   getStr(types.KeyAsset0Name),
		Asset1:   getStr(types.KeyAsset1Name),
		Reserve0: getReserve0().String(),
		Reserve1: getReserve1().String(),
		Fee:      getFee().Uint64(),
		TotalLp:  getTotalLp().String(),
	}

	resultBytes, err := tinyjson.Marshal(&poolInfo)
	if err != nil {
		ce.CustomAbort(
			ce.WrapContractError(ce.ErrJson, err, "failed to serialize output"),
		)
	}

	result := string(resultBytes)
	return &result
}

// // Update the authorized router contract (owner only)
// // Payload: router contract ID string (e.g. "vsc1BoZJMQqpmdLxUfyRt5Tz82YM7Z57r7Dos7")
// //
// //go:wasmexport update_router
// func UpdateRouter(payload *string) *string {
// 	env := sdk.GetEnv()
// 	ownerPtr := sdk.GetEnvKey("contract.owner")
// 	if ownerPtr == nil || env.Caller.String() != *ownerPtr {
// 		ce.CustomAbort(
// 			ce.NewContractError(ce.ErrNoPermission, "action must be performed by the contract owner"),
// 		)
// 	}
// 	if payload == nil || *payload == "" {
// 		ce.CustomAbort(
// 			ce.NewContractError(ce.ErrInput, "router contract ID required"),
// 		)
// 	}
// 	setStr(types.KeyRouter, *payload)
// 	return nil
// }

// Claim fees (system only)
//
//go:wasmexport claim_fees
func ClaimFees(payload *string) *string {
	// Fee destination: contract owner receives fees.
	// HiveWithdraw requires a valid hive: address and only supports HBD.
	// Mapped assets are transferred via the mapping contract.
	ownerPtr := sdk.GetEnvKey("contract.owner")
	if ownerPtr == nil || *ownerPtr == "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrStateAccess, "contract owner not set"))
	}
	owner := *ownerPtr

	env := sdk.GetEnv()
	if env.Caller.String() != owner {
		ce.CustomAbort(ce.NewContractError(ce.ErrNoPermission, "only the contract owner can claim fees"))
	}

	f0 := getBigInt(types.KeySystemFee0)
	f1 := getBigInt(types.KeySystemFee1)

	if f0.Sign() == 1 {
		setBigInt(types.KeySystemFee0, big.NewInt(0))
		asset0, err := getAsset0()
		if err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrStateAccess, err, "claim_fees: cannot read asset0"))
		}
		if asset0.MappingContract() == "" {
			sdk.HiveWithdraw(sdk.Address(owner), f0, sdk.Asset(asset0.Name()))
		} else {
			if err := asset0.TransferAsset(owner, f0); err != nil {
				ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "error transferring fee asset0"))
			}
		}
	}
	if f1.Sign() == 1 {
		setBigInt(types.KeySystemFee1, big.NewInt(0))
		asset1, err := getAsset1()
		if err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrStateAccess, err, "claim_fees: cannot read asset1"))
		}
		if asset1.MappingContract() == "" {
			sdk.HiveWithdraw(sdk.Address(owner), f1, sdk.Asset(asset1.Name()))
		} else {
			if err := asset1.TransferAsset(owner, f1); err != nil {
				ce.CustomAbort(ce.WrapContractError(ce.ErrTransaction, err, "error transferring fee asset1"))
			}
		}
	}

	setTimestamp(types.KeyFeeLastClaim, sdk.GetEnv().Timestamp)
	return nil
}

// Migrate contract state to latest version.
// Owner-only. Each version runs once; re-calling is a no-op.
// Payload: JSON {"router_contract": "vsc1..."} (optional, for v1)
//
//go:wasmexport migrate
func Migrate(payload *string) *string {
	env := sdk.GetEnv()
	ownerPtr := sdk.GetEnvKey("contract.owner")
	if ownerPtr == nil || env.Caller.String() != *ownerPtr {
		ce.CustomAbort(ce.NewContractError(ce.ErrAuth, "owner only"))
	}

	version := getStr(types.KeyMigrateVer)

	// --- v1: populate cached asset name keys (a1n, a2n) and router (rtr) ---
	if version < "1" {
		// Read from old JSON keys directly (getAsset0/getAsset1 use new keys that don't exist yet)
		a0, err := asset.AssetFromJson(getStr("a1"))
		if err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrStateAccess, err, "migrate v1: cannot read asset0"))
		}
		a1, err := asset.AssetFromJson(getStr("a2"))
		if err != nil {
			ce.CustomAbort(ce.WrapContractError(ce.ErrStateAccess, err, "migrate v1: cannot read asset1"))
		}
		setStr("a1n", a0.Name())
		setStr("a2n", a1.Name())

		if payload != nil && *payload != "" {
			// Simple extraction: {"router_contract": "vsc1..."}
			p := *payload
			if idx := strings.Index(p, "router_contract"); idx >= 0 {
				// Find the value after the key
				rest := p[idx+len("router_contract"):]
				// Skip past ": " or ":" and opening quote
				start := strings.IndexByte(rest, '"')
				if start >= 0 {
					rest = rest[start+1:]
					end := strings.IndexByte(rest, '"')
					if end > 0 {
						setStr(types.KeyRouter, rest[:end])
					}
				}
			}
		}

		setStr(types.KeyMigrateVer, "1")
		sdk.Log(logMigrate("1", a0.Name(), a1.Name()))
	}

	// --- v2: decompose JSON asset blobs into individual keys, rename to 0-indexed ---
	if version < "2" {
		// Read old 1-indexed names (set by v1)
		oldAsset0Name := getStr("a1n")
		oldAsset1Name := getStr("a2n")

		// Parse old JSON blobs to extract mapping contract IDs
		var asset0Mapping, asset1Mapping string
		if a0, err := asset.AssetFromJson(getStr("a1")); err == nil {
			asset0Mapping = a0.MappingContract()
		}
		if a1, err := asset.AssetFromJson(getStr("a2")); err == nil {
			asset1Mapping = a1.MappingContract()
		}

		// Write to new 0-indexed individual keys
		setStr(types.KeyAsset0Name, oldAsset0Name)
		setStr(types.KeyAsset1Name, oldAsset1Name)
		setStr(types.KeyAsset0Mapping, asset0Mapping)
		setStr(types.KeyAsset1Mapping, asset1Mapping)

		setStr(types.KeyMigrateVer, "2")
		version = "2"
	}

	// --- v3: convert fee-last-claim timestamp from ISO string to 8-byte Unix epoch ---
	if version < "3" {
		oldTs := getStr(types.KeyFeeLastClaim)
		if oldTs != "" {
			// Old format is an ISO string; setTimestamp parses and re-stores as binary.
			setTimestamp(types.KeyFeeLastClaim, oldTs)
		}
		setStr(types.KeyMigrateVer, "3")
		version = "3"
	}

	// --- v4: enforce lexicographic asset ordering (asset0 < asset1) ---
	if version < "4" {
		a0n := getStr(types.KeyAsset0Name)
		a1n := getStr(types.KeyAsset1Name)
		if a0n > a1n {
			// Swap asset names
			setStr(types.KeyAsset0Name, a1n)
			setStr(types.KeyAsset1Name, a0n)

			// Swap mapping contracts
			m0 := getStr(types.KeyAsset0Mapping)
			m1 := getStr(types.KeyAsset1Mapping)
			setStr(types.KeyAsset0Mapping, m1)
			setStr(types.KeyAsset1Mapping, m0)

			// Swap reserves
			r0 := getReserve0()
			r1 := getReserve1()
			setReserve0(r1)
			setReserve1(r0)

			// Swap accumulated system fees
			f0 := getBigInt(types.KeySystemFee0)
			f1 := getBigInt(types.KeySystemFee1)
			setBigInt(types.KeySystemFee0, f1)
			setBigInt(types.KeySystemFee1, f0)
		}
		setStr(types.KeyMigrateVer, "4")
		version = "4"
	}

	// --- v5: reserves no larger than what the pool holds (DAO-POOL-BOOKS-DEFICIT-1) ---
	if version < "5" {
		reconcileReservesToHoldings()
		setStr(types.KeyMigrateVer, "5")
		version = "5"
	}

	// --- future migrations go here ---
	// Make sure to set the latest migration version in init as well.

	resultStr := getStr(types.KeyMigrateVer)
	return &resultStr
}
