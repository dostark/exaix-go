import ts from "typescript";
import type { ISourceFile } from "../loader.ts";

/** One readiness finding. */
export interface IFinding {
  readonly rule: string;
  readonly file: string;
  readonly line: number;
  readonly message: string;
  readonly hazard: string;
}

/** Reports direct Deno API calls that the platform seam must replace. */
export function denoApiFindings(file: ISourceFile): IFinding[] {
  const source = ts.createSourceFile(file.path, file.text, ts.ScriptTarget.Latest, true);
  const findings: IFinding[] = [];
  const visit = (node: ts.Node): void => {
    if (ts.isPropertyAccessExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === "Deno") {
      findings.push({
        rule: "deno-api",
        file: file.path,
        line: source.getLineAndCharacterOfPosition(node.getStart()).line + 1,
        message: "Direct Deno API call; route it through the platform seam.",
        hazard: "platform",
      });
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return findings;
}
