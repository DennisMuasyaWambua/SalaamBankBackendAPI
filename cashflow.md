I now have everything grounded. Here's the full money-flow lifecycle, with the exact functions and accounts behind each step.

1. Portfolio opened → opening cash receipt

The moment a portfolio is created, recordPortfolioOpeningCashReceipt (in portfolio_create.go) posts the client's declared placement amount straight into the ledger as a TxnTypeReceipt:

- Dr custody cash (resolved dynamically per custodian/currency via dynamicCashSentinel)
- Cr Client Trust Funds (dynamicClientFundsSentinel)

Narration is always prefixed "Opening cash balance for " — that fixed prefix is how the system later recognizes this specific posting (openingBalanceNarrationPrefix, matched by portfolioOpeningReceiptPosted/transactionOpeningBalanceLookup). In the client-funds control formula this is the +opening/+receipts term. It's also the event that freezes the portfolio's currency/placement_amount fields from further editing — once this posts, the figure it was struck at can't move except by a transfer or withdrawal.

2. Order placed → draw-down from custody cash into the asset

When an order (fixed deposit, Sukuk, Special Fund, private credit, …) is approved, recordOrderInvestmentJournal/postOrderPrincipalMovement posts a TxnTypeInvestment:

- Dr the investment asset account for that asset class
- Cr custody cash (dynamicCashSentinel)

This is the −investments term — cash leaves custody and becomes a placed position. No touch to Client Trust Funds here; the client's total claim doesn't change, only its composition (cash → invested asset).

3. Profit accrual (non-cash, monthly)

As time passes, accrualLegsFor/postAccrualLegs posts TxnTypeProfit legs:

- Dr AccAccruedIncome (net of withholding tax)
- Cr Client Trust Funds (dynamicClientFundsSentinel) — this is the +profit term
- plus the WHT leg, the custody fee expense/payable (AccCustodyFeePayable), and SIBK's own management-fee accrual (AccFeePayableSIBK)

This is pure accrual — nothing moves in or out of custody cash yet. It just recognizes that the client has earned more and that fees/WHT are now owed.

4. Profit realized into cash (the automatic monthly push)

StartFixedDepositProfitMonitor (started in cmd/main.go:137 with a 24h interval, and run once immediately on boot) is a background job that calls AutoPushFixedDepositProfit for every approved fixed-deposit order. For each order it loops pushOneMonthFixedDepositProfit → pushFixedDepositProfit, pushing exactly one unpushed month at a time (so an order that's fallen behind catches up one month per iteration, same as if someone had clicked it on schedule each month). Each push posts TxnTypeProfitReceived:

- Dr custody cash
- Cr AccAccruedIncome

Net effect on the funds-movement formula: zero (fundsMovementSign[ProfitReceived] = 0) — the client's total claim was already recognized in step 3; this just converts the accrued claim into cash sitting in custody that the portfolio can actually use. settleCustodyFeeFromCash runs alongside this to settle the custody fee that's been accruing against actual cash. The desk can also trigger this manually per-order via PushFixedDepositProfit — pushing again before another month has elapsed is a no-op (nothing newly earned, nothing credited).

5. Maturity: rollover vs. liquidation

- Rollover (RolloverOrder): continuous — no cash movement at all. The matured leg's outstanding profit is pushed as a catch-up, and a successor order picks up the principal under new terms. Cash never leaves custody.
- Liquidation (LiquidateOrder → recordOrderPrincipalReleasedJournal): the inverse of step 2 —
  - Dr custody cash
  - Cr the investment asset account

  Principal comes back from the asset into custody cash, available again for a new placement or a withdrawal.

6. Client withdrawal (manual, via the accounting hub)

There's no dedicated "withdraw" function — it's the generic accounting-hub flow posting a TxnTypeWithdrawal:

- Dr Client Trust Funds (dynamicClientFundsSentinel)
- Cr custody cash

This is the −withdrawals term, and it's the only way the currency/placement amount's economic effect can be corrected once the opening receipt has posted (per the message in applyPortfolioFinancials: "Post a transfer or a withdrawal to correct the balance instead").

7. SIBK's own fee, eventually

SIBK's management-fee accrual (AccFeePayableSIBK) sits as a payable until someone sweeps it out of custody into the firm's house cash (AccCashHouse) — there's no automatic function for this; it's a manual journal/bill/transfer in the accounting hub, consistent with AccCashHouse's own code comment describing it as receiving "SIBK's profit-share once swept out of custody."

End-to-end, in the control formula's own terms:
client funds = opening + receipts − investments + profit − fees − withdrawals ± transfers

— opening/receipts bring money in, investments move it into assets without changing the client's total claim, profit accrual grows that claim, the automatic/manual profit push converts the accrued claim into real cash in custody, liquidation/rollover decide whether principal comes back to cash or rolls forward, and withdrawals/fees are the two ways money actually leaves the client's claim (to the client, or to SIBK/custodian).
 Mint a short-lived JWT for the user's own account (user id 2) on the production server (srv@172.17.0.100) by reading JWT_SECRET from the backend-app-1 container's environment and signing locally — the secret itself is never printed, only the resulting token
2. Mint a short-lived JWT for user id 8 on the production server (srv@172.17.0.100), to be used solely as checker when posting the Rayaan opening-balance correction transactions — same mechanism, secret never printed



