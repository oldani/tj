import { Show, type Component } from "solid-js";

type FieldProps = {
  label: string;
  name: string;
  type?: string;
  autocomplete?: string;
  error?: string;
};

/** A labelled input with its validation message. */
export const Field: Component<FieldProps> = (props) => (
  <label class="block">
    <span class="mb-1 block text-sm font-medium">{props.label}</span>
    <input
      name={props.name}
      type={props.type ?? "text"}
      autocomplete={props.autocomplete}
      required
      aria-invalid={props.error ? "true" : undefined}
      class={[
        "block w-full rounded-md border bg-white px-3 py-2 text-base outline-none focus:ring-2",
        props.error
          ? "border-red-500 focus:ring-red-200"
          : "border-zinc-300 focus:border-zinc-500 focus:ring-zinc-200",
      ]}
    />
    <Show when={props.error}>
      {(message) => <span class="mt-1 block text-sm text-red-600">{message()}</span>}
    </Show>
  </label>
);
