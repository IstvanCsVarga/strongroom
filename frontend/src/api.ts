// The app's Go service, and one shape for everything that goes wrong.
import type { CancellablePromise } from "@wailsio/runtime";
import type { Problem } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
import { Reason } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";

export * as service from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/service";
export type { Activation, Changed, Compared, Comparison, Copied, Eligibility, EligibleRole, Exported, Found, Imported, Look, Problem, Progress, Saved, Settings, State, Update } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Verdict } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Method, type Tenant } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/auth/models";
export { Expiry } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
export { Kind, Outcome, Place, Reach, Reason, Refusal, Setting } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";
export type { CertificateInfo, Item, KeyInfo, Properties, Protection, Vault } from "../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";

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

/** until gives up on a call as soon as signal says so. */
export function until<T>(signal: AbortSignal, call: CancellablePromise<T>): Promise<T> {
  return call.cancelOn(signal);
}
