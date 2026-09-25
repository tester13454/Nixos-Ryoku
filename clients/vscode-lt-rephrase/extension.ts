import * as vscode from "vscode";

const endpoint = "http://localhost:8080/v2/rephrase";

async function rephraseSelection(): Promise<void> {
  const editor = vscode.window.activeTextEditor;
  if (!editor) {
    void vscode.window.showErrorMessage("Open a text editor first.");
    return;
  }
  const selection = editor.selection;
  const selectedText = editor.document.getText(selection);
  if (!selectedText.trim()) {
    void vscode.window.showWarningMessage("Select text before running rephrase.");
    return;
  }
  try {
    const response = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: selectedText }),
    });
    if (!response.ok) {
      throw new Error(`Rephrase request failed: ${response.status}`);
    }
    const payload = (await response.json()) as { result?: unknown };
    if (typeof payload.result !== "string") {
      throw new Error("Rephrase response did not contain result.");
    }
    await editor.edit(editBuilder => editBuilder.replace(selection, payload.result as string));
  } catch (error) {
    const message = error instanceof Error ? error.message : "Rephrase failed.";
    void vscode.window.showErrorMessage(message);
  }
}

export function activate(context: vscode.ExtensionContext): void {
  context.subscriptions.push(
    vscode.commands.registerCommand("ltRephrase.rephrase", rephraseSelection),
  );
}

export function deactivate(): void {}
