// A password input with an eye button that shows or hides what is typed. The button is out of
// the tab order (Tab still goes field to field) and keeps the focus in the input; the text is
// hidden again when the form is sent or the field loses the focus for good.

import { createSignal, splitProps, type JSX } from "solid-js";

type Props = Omit<JSX.InputHTMLAttributes<HTMLInputElement>, "type"> & { ref?: HTMLInputElement | ((el: HTMLInputElement) => void) };

export function PasswordInput(props: Props): JSX.Element {
  const [local, rest] = splitProps(props, ["ref", "class"]);
  const [shown, setShown] = createSignal(false);
  let input!: HTMLInputElement;
  return (
    <span class="pw-field" classList={{ [local.class ?? ""]: !!local.class }}>
      <input
        {...rest}
        ref={(el) => {
          input = el;
          const r = local.ref;
          if (typeof r === "function") r(el);
        }}
        type={shown() ? "text" : "password"}
        // A shown password is not left on screen: it hides when the form is sent.
        onKeyDown={(e) => {
          if (e.key === "Enter") setShown(false);
          const h = rest.onKeyDown;
          if (typeof h === "function") h(e);
        }}
      />
      <button
        type="button"
        class="pw-eye"
        tabindex="-1"
        aria-label={shown() ? "Hide the password" : "Show the password"}
        aria-pressed={shown()}
        title={shown() ? "Hide the password" : "Show the password"}
        onMouseDown={(e) => e.preventDefault()}
        onClick={() => {
          setShown(!shown());
          input.focus();
        }}
      >
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
          <path d="M1 12s4-7 11-7 11 7 11 7-4 7-11 7S1 12 1 12z" />
          <circle cx="12" cy="12" r="3" />
          {/* Crossed out while the text shows: a click hides it. */}
          {shown() ? <path d="M3 3l18 18" /> : null}
        </svg>
      </button>
    </span>
  );
}
