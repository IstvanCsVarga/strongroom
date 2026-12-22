import type { ReactNode } from "react";
import { Kind } from "./api";

// One grid of 16, one stroke, the colour of the text next to it.
const icon = (drawing: ReactNode) => () => (
  <svg className="icon" viewBox="0 0 16 16" aria-hidden="true">
    {drawing}
  </svg>
);

/** Mark is the app's own icon, build/icon.svg. */
export const Mark = () => (
  <svg className="mark" viewBox="0 0 32 32" aria-hidden="true">
    <rect width="32" height="32" rx="7" fill="#0a3a40" />
    <path fill="#5cc3cc" d="M6 4h20a2 2 0 0 1 2 2v20a2 2 0 0 1-2 2h-6l-2-9.417a5 5 0 1 0-4 0L12 28H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z" />
  </svg>
);

export const Secret = icon(
  <>
    <rect x="1.75" y="4.25" width="12.5" height="7.5" rx="2" />
    <path d="M5 8h.01M8 8h.01M11 8h.01" className="dots" />
  </>,
);
export const Key = icon(
  <>
    <circle cx="5.25" cy="10.75" r="3" />
    <path d="m7.4 8.6 5.85-5.85M10.9 5.1l2 2" />
  </>,
);
export const Certificate = icon(
  <>
    <circle cx="8" cy="6.25" r="4" />
    <path d="m5.4 9.4-.9 4.35L8 12.1l3.5 1.65-.9-4.35" />
  </>,
);
export const Vault = icon(
  <>
    <rect x="1.75" y="2.25" width="12.5" height="10.5" rx="1.5" />
    <circle cx="8" cy="7.5" r="2.5" />
    <path d="M8 3.75V5M8 10v1.25M4.25 7.5H5.5M10.5 7.5h1.25M4 12.75v1.5M12 12.75v1.5" />
  </>,
);
export const Search = icon(<path d="M11.25 6.75a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0Zm-1.3 3.2 4 4" />);
export const Funnel = icon(<path d="M2.25 2.75h11.5l-4.5 5.5v3.5l-2.5 1.5v-5l-4.5-5.5Z" />);
export const Pin = icon(<path d="M5.75 2.25h4.5M6.5 2.25v4L4.25 8.5v1.25h7.5V8.5L9.5 6.25v-4M8 9.75v4" />);
export const Pinned = icon(<path d="M5.75 2.25h4.5M6.5 2.25v4L4.25 8.5v1.25h7.5V8.5L9.5 6.25v-4M8 9.75v4" fill="currentColor" />);
export const Close = icon(<path d="m4.25 4.25 7.5 7.5M11.75 4.25l-7.5 7.5" />);
export const Copy = icon(
  <>
    <rect x="5.75" y="5.75" width="8" height="8" rx="1.5" />
    <path d="M10.25 5.75V3.5a1.25 1.25 0 0 0-1.25-1.25H3.5A1.25 1.25 0 0 0 2.25 3.5V9a1.25 1.25 0 0 0 1.25 1.25h2.25" />
  </>,
);
export const Eye = icon(
  <>
    <path d="M1.5 8S3.9 3.75 8 3.75 14.5 8 14.5 8 12.1 12.25 8 12.25 1.5 8 1.5 8Z" />
    <circle cx="8" cy="8" r="1.9" />
  </>,
);
export const EyeOff = icon(
  <>
    <path d="M1.5 8S3.9 3.75 8 3.75 14.5 8 14.5 8 12.1 12.25 8 12.25 1.5 8 1.5 8Z" />
    <path d="m3 13 10-10" />
  </>,
);
export const Refresh = icon(<path d="M13.25 8a5.25 5.25 0 1 1-1.6-3.8M13.5 1.9v3h-3" />);
export const Outside = icon(<path d="M9.25 2.75h4v4M13.25 2.75 7.5 8.5M11.5 9.5v2.75a1 1 0 0 1-1 1H3.75a1 1 0 0 1-1-1V5.5a1 1 0 0 1 1-1H6.5" />);
export const Columns = icon(<path d="M2.75 3.25h10.5v9.5H2.75zM6.25 3.25v9.5M9.75 3.25v9.5" />);
export const Chevron = icon(<path d="m4.5 6.25 3.5 3.5 3.5-3.5" />);
export const Plus = icon(<path d="M8 3.25v9.5M3.25 8h9.5" />);
export const Bin = icon(<path d="M2.75 4.25h10.5M6.25 4.25v-1.5h3.5v1.5M4 4.25l.6 8.1a1 1 0 0 0 1 .9h4.8a1 1 0 0 0 1-.9l.6-8.1M6.75 6.75v4M9.25 6.75v4" />);
export const Download = icon(<path d="M8 2.5v7.25M4.75 6.75 8 10l3.25-3.25M2.75 10.75v1.5a1 1 0 0 0 1 1h8.5a1 1 0 0 0 1-1v-1.5" />);
export const Into = icon(<path d="M2.25 8h7.5M6.75 5l3 3-3 3M9.25 2.75h3a1 1 0 0 1 1 1v8.5a1 1 0 0 1-1 1h-3" />);
export const Sides = icon(<path d="M2.25 5.25h11.5M10.75 2.25l3 3-3 3M13.75 10.75H2.25M5.25 7.75l-3 3 3 3" />);
export const Terminal = icon(
  <>
    <rect x="1.75" y="2.75" width="12.5" height="10.5" rx="2" />
    <path d="m4.75 6 2 2-2 2M8.5 10h2.75" />
  </>,
);
export const Shield = icon(<path d="M8 1.75 13.25 3.75v4c0 3.2-2.2 5.4-5.25 6.5C4.95 13.15 2.75 10.95 2.75 7.75v-4L8 1.75Z" />);
export const Unknown = icon(<path d="M8 13.25a5.25 5.25 0 1 0 0-10.5 5.25 5.25 0 0 0 0 10.5ZM6.4 6.6a1.7 1.7 0 1 1 2.5 1.5c-.6.35-.9.7-.9 1.3M8 11.3v.05" />);
export const Check = icon(<path d="m3.25 8.5 3 3 6.5-7" />);
export const Sliders = icon(
  <>
    <path d="M2 5h6.25M12.25 5H14M2 11h1.75M7.75 11H14" />
    <circle cx="10.25" cy="5" r="1.9" />
    <circle cx="5.75" cy="11" r="1.9" />
  </>,
);
export const Warning = icon(<path d="M8 2.25 14.5 13.5h-13L8 2.25ZM8 6.5v3.25M8 11.6v.05" />);
export const Person = icon(
  <>
    <circle cx="8" cy="5.25" r="2.75" />
    <path d="M2.75 13.75c.5-2.9 2.6-4.25 5.25-4.25s4.75 1.35 5.25 4.25" />
  </>,
);

const kinds = { [Kind.Secret]: Secret, [Kind.Key]: Key, [Kind.Certificate]: Certificate, [Kind.$zero]: Secret };
export const KindIcon = ({ kind }: { kind: Kind }) => {
  const Icon = kinds[kind];
  return <Icon />;
};
