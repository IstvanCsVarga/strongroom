// The app's Go service, and one shape for everything that goes wrong.
import type { CancellablePromise } from "@wailsio/runtime";
import type { Problem } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
import { Reason } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";

export * as service from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/service";
export type { Activation, CertificateFile, Changed, Compared, Comparison, Copied, Creation, Eligibility, EligibleRole, Exported, Found, Imported, Look, PolicyChange, Problem, Progress, Saved, Settings, State, Update } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Verdict } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Method, type Tenant } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/auth/models";
export { Expiry } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Kind, Level, Making, Outcome, Place, Reach, Reason, Refusal, Setting } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";
export type { CertificateInfo, Item, KeyInfo, Properties, Protection, Vault, Want } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";

/**
 * problem turns whatever was thrown into something to explain. The service's
 * own errors carry a Problem. Others, such as a crash in Go, do not.
 */
export function problem(e: unknown): Problem {
  // What is one already stays as it is: its message is not that of an Error.
  if (typeof e === "object" && e !== null && !(e instanceof Error) && "reason" in e && "message" in e) return e as Problem;
  return {
    reason: Reason.Other,
    message: e instanceof Error ? e.message : String(e),
    address: "",
    public: false,
    tenant: "",
    signIn: "",
    intercepted: false,
    ...(e as { cause?: Partial<Problem> } | undefined)?.cause,
  };
}

/**
 * tried is problem for a change that was sent to Go. What Go says about one comes with its reason, also that there
 * was no clear answer. Anything else, such as a crash in Go, is no answer of Go's: nobody knows how far the change
 * has come by then, so that is no clear answer either.
 */
export function tried(e: unknown): Problem {
  const why = problem(e);
  return (e as { cause?: unknown } | undefined)?.cause ? why : { ...why, reason: Reason.Unsure };
}

/** until gives up on a call as soon as signal says so. */
export function until<T>(signal: AbortSignal, call: CancellablePromise<T>): Promise<T> {
  return call.cancelOn(signal);
}
