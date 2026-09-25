module.exports = async ({ app }) => {
  const editor = app.workspace.activeEditor?.editor;
  const selection = editor?.getSelection();
  if (!editor || !selection) {
    new Notice("Select text before running the rephrase macro.");
    return;
  }
  try {
    const response = await fetch("http://localhost:8080/v2/rephrase", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: selection }),
    });
    if (!response.ok) {
      throw new Error(`rephrase request failed: ${response.status}`);
    }
    const payload = await response.json();
    if (typeof payload.result !== "string") {
      throw new Error("rephrase response did not contain result");
    }
    editor.replaceSelection(payload.result);
  } catch (error) {
    new Notice(error instanceof Error ? error.message : "Rephrase failed.");
  }
};
