import { render } from "@solidjs/testing-library";
import { captureArtifact, expectNoDiagnostics } from "@solidjs/diagnostics";
import { createSignal, flush } from "solid-js";
import { describe, expect, test } from "vitest";
import { Field } from "@/components/Field";

describe("<Field />", () => {
  test("shows and clears an error", async () => {
    // captureArtifact opens Solid's dev-mode channels around the scenario and
    // folds any coded reactive anti-patterns it saw into one artifact.
    const { artifact } = await captureArtifact(
      () => {
        const [error, setError] = createSignal<string>();
        const { getByRole, queryByText } = render(() => (
          <Field label="Email" name="email" error={error()} />
        ));
        const input = getByRole("textbox", { name: "Email" });
        expect(input).not.toHaveAttribute("aria-invalid");

        setError("is taken");
        flush(); // Solid batches DOM updates; flush() applies them now.
        expect(input).toHaveAttribute("aria-invalid", "true");
        expect(queryByText("is taken")).toBeInTheDocument();

        setError(undefined);
        flush();
        expect(queryByText("is taken")).not.toBeInTheDocument();
      },
      { scenario: "field-error" },
    );
    // Each code maps to its repair in
    // node_modules/solid-js/skills/reactivity-diagnostics/SKILL.md.
    expectNoDiagnostics(artifact);
  });
});
