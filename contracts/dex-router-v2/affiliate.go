package main

import (
	"math/big"
	"strconv"
	"strings"

	"github.com/vsc-eco/dex-contracts/contracts/types"
	"github.com/vsc-eco/dex-contracts/sdk"

	ce "github.com/vsc-eco/dex-contracts/contracterrors"
)

// AFFILIATE-HBD-1 (owner 12-18): the interface's fee (beneficiary/ref_bps) is
// taken once per swap, at the swap's HBD point, as Chainflip takes its broker
// fee in USDC (cf-swapping take_broker_fees, swap_into_stable_taking_fees):
//
//	input is HBD        the fee comes off the input before the pool
//	through HBD         the fee comes off the HBD between the two hops
//	output is HBD       the pool takes it from its output (the pool's referral)
//	a pool without HBD  the pool takes it from its output (no HBD point)
//
// A swap has one HBD point, so it cannot be charged twice, and the fee is paid
// in HBD wherever the swap starts or ends. Before this the router passed the
// fee to the pool on the last hop only, so the beneficiary was paid in the
// output asset (BTC, ETH, USDC or a custom token).
//
// Refunds never pay it (THORChain manager_txout_current.go takeAffiliateFee):
// a failed swap is rolled back with its fee, and a held payout's swap back
// carries no beneficiary.

// maxAffiliateBps is the most an interface may take: THORChain's per-swap
// affiliate cap (types/msg_swap.go MaxAffiliateFeeBasisPoints) and
// Chainflip's broker cap (validate_broker_fees), both 1,000 bps. Above it the
// swap fails, and its input goes back the way a failed swap's does.
const maxAffiliateBps = 1000

// affiliateFee is who is paid the interface's fee and how large it is.
type affiliateFee struct {
	to  string
	bps uint64
}

func (f affiliateFee) on() bool { return f.bps > 0 }

// swapAffiliate reads and checks the instruction's fee. No ref_bps, or 0, is
// no fee. A fee needs a beneficiary that is a Magi address and is not the
// router (its balance has no way out, DX-L07).
func swapAffiliate(instruction types.DexInstruction, routerId string) affiliateFee {
	if instruction.RefBps == nil || *instruction.RefBps == 0 {
		return affiliateFee{}
	}
	bps := *instruction.RefBps
	if bps > maxAffiliateBps {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput,
			"ref_bps "+strconv.FormatUint(bps, 10)+" is above "+strconv.Itoa(maxAffiliateBps)))
	}
	to := ""
	if instruction.Beneficiary != nil {
		to = strings.TrimSpace(*instruction.Beneficiary)
	}
	if to == "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "ref_bps needs a beneficiary"))
	}
	if sdk.VerifyAddress(to) == "unknown" {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "beneficiary address ["+to+"] invalid"))
	}
	if to == "contract:"+routerId {
		ce.CustomAbort(ce.NewContractError(ce.ErrInput, "beneficiary cannot be the router contract itself"))
	}
	return affiliateFee{to: to, bps: bps}
}

// cut is the fee on amount, rounded down: never more than amount.
func (f affiliateFee) cut(amount *big.Int) *big.Int {
	if !f.on() || amount == nil || amount.Sign() <= 0 {
		return new(big.Int)
	}
	c := new(big.Int).Mul(amount, new(big.Int).SetUint64(f.bps))
	return c.Div(c, big.NewInt(10_000))
}

// payHbd pays the fee on amount, HBD the router holds, and returns what is
// left for the swap.
func (f affiliateFee) payHbd(amount *big.Int) *big.Int {
	c := f.cut(amount)
	if c.Sign() > 0 {
		sdk.HiveTransfer(sdk.Address(f.to), c, sdk.AssetHbd)
		sdk.Log("afee|t=" + f.to + "|a=hbd|f=" + c.String())
	}
	return new(big.Int).Sub(amount, c)
}

// poolFee is the beneficiary and ref_bps to hand the pool: only when the pool
// takes the fee (the output is HBD, or the pool has no HBD side).
func (f affiliateFee) poolFee() (*string, *uint64) {
	if !f.on() {
		return nil, nil
	}
	to, bps := f.to, f.bps
	return &to, &bps
}

// preFundHbdLessFee moves an HBD input into the pool less the fee, which goes
// to the beneficiary, and returns what went into the pool.
func preFundHbdLessFee(amount string, toPool string, drawn bool, fee affiliateFee) (*big.Int, error) {
	amt, ok := new(big.Int).SetString(amount, 10)
	if !ok || amt.Sign() <= 0 {
		return nil, ce.NewContractError(ce.ErrInput, "amount must be positive")
	}
	if !drawn {
		sdk.HiveDraw(amt, sdk.AssetHbd)
	}
	rest := fee.payHbd(amt)
	sdk.HiveTransfer(sdk.Address("contract:"+toPool), rest, sdk.AssetHbd)
	return rest, nil
}
