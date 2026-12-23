import { createContext } from "react";
import type { Kind, Settings, State, Tenant, Update } from "./api";
import type { Loaded } from "./hooks";
import type { Closed } from "./Trouble";

/** Secret is what to copy. */
export type Secret = {
  vault: string;
  name: string;
  /** version is empty for the current one. */
  version?: string;
  /** older says that version is not the current one. */
  older?: boolean;
  /** part is empty for all of it. */
  part?: string;
};

/** Place is the item whose address or name to copy, or the vault itself if it has no kind and no name. */
export type Place = {
  vault: string;
  kind?: Kind;
  name?: string;
  /** version is empty for the address of the item itself. */
  version?: string;
  /** reference is for what an App Service takes in place of a secret's value. */
  reference?: boolean;
};

/** App is what every part of the window can use. */
export type App = {
  settings: Settings;
  /** session.connection grows with every sign-in. Go starts all lists over then. */
  session: State;
  tenants: Loaded<Tenant[] | null>;
  update: Loaded<Update>;
  /** signIn opens the browser. Pass a problem's signIn to solve that problem. */
  signIn: (problem?: string) => void;
  /** takeCLI changes to whoever is signed in to the Azure CLI, which takes a while. */
  takeCLI: () => void;
  askingCLI: boolean;
  /** enter shows the session that Go has changed to, unless there is a newer one. */
  enter: (s: State) => void;
  copy: (s: Secret) => void;
  /** uncopied is the copy that a vault has refused for lack of a role, while the bar with the clipboard says so: which vault, and when. */
  uncopied?: { vault: string; at: number };
  /** explain takes what a vault has for the copy that it has refused so, and with nothing takes that back. */
  explain: (vault: string, has?: Closed) => void;
  /** forget takes away what the bar says of the last copy. */
  forget: () => void;
  /** copyAddress copies where an item is, which is no secret. */
  copyAddress: (p: Place) => void;
  /** copyName copies what an item is called, which is none either. */
  copyName: (p: Place) => void;
  /** copyPassword copies the password of the file that was saved last. */
  copyPassword: (file: string) => void;
  /** holdsPassword says that Go has put it on the clipboard, for some seconds or for good. */
  holdsPassword: (file: string, seconds: number) => void;
  /** fail shows a problem that belongs to no place in particular. What it returns takes that one away again, if it is still shown. */
  fail: (e: unknown) => () => void;
  /** save waits for a setting to be saved and shows it. It throws a Problem. */
  save: (call: PromiseLike<void>) => PromiseLike<void>;
  /** gone is when a dialog of the window went away last. Every dialog writes it. */
  gone: { at: number };
};

export const AppContext = createContext<App>(null!);

/** noFiles is what a button for a file with secrets says where the organization forbids such files, and nothing elsewhere. Go refuses them there. */
export const noFiles = (app: App) => (app.settings.rules.noFiles ? "Your organization does not allow files with secrets." : "");
