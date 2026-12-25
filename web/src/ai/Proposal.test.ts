import { describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { ProposalCard } from "./Proposal";
import type { Card } from "./wire";

const NOW = Date.parse("2026-12-05T12:00:00Z");
const later = (ms: number) => new Date(NOW + ms).toISOString();

const baseCard = (extra: Partial<Card> = {}): Card => ({
  id: "p1",
  kind: "scale",
  gvr: "apps/v1/deployments",
  namespace: "default",
  name: "web",
  replicasFrom: 1,
  replicasTo: 3,
  impact: "high risk: scales production",
  warnings: ["HPA is active"],
  reason: "handle traffic",
  risk: "more memory",
  undo: "scale back to 1",
  executable: true,
  typeName: false,
  expires: later(120_000),
  ...extra,
});

describe("ProposalCard", () => {
  it("renders live scale card with facts, server risk label, open link, confirm/reject, and hint", () => {
    const onOpen = vi.fn();
    const onConfirm = vi.fn();
    const onReject = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard(),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm,
          onReject,
          onOpen,
          hint: "wait a moment",
        }) as any,
      root,
    );

    const out = textOf(root);
    expect(out).toContain("Scale");
    expect(out).toContain("deployments/default/web");
    expect(out).toContain("1 → 3");
    expect(out).toContain("HPA is active");
    expect(out).toContain("its guess");
    expect(out).toContain("handle traffic");
    expect(out).toContain("scale back to 1");
    expect(out).toContain("wait a moment");

    const btns = findAll(root, "button");
    btns[0]!.props.onClick(); // open object
    expect(onOpen).toHaveBeenCalled();
    btns[1]!.props.onClick(); // confirm
    expect(onConfirm).toHaveBeenCalled();
    btns[2]!.props.onClick(); // reject
    expect(onReject).toHaveBeenCalled();
    dispose();
  });

  it("renders apply card with diff, conflict alert, force apply button, busy state, and empty diff fallback", () => {
    const onForce = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({
            kind: "apply",
            before: "a: 1\nb: 2\n",
            after: "a: 1\nb: 3\n",
            impact: "",
            warnings: [],
          }),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          conflict: 'conflict with "kubectl"',
          onForce,
          onReject: vi.fn(),
        }) as any,
      root,
    );

    const out = textOf(root);
    expect(out).toContain("Other field managers own fields");
    expect(out).toContain('conflict with "kubectl"');
    expect(out).toContain("Force apply");
    expect(out).toContain("risk"); // not serverRisk

    const forceBtn = findAll(root, "button").find((b) => textOf(b).includes("Force apply"))!;
    forceBtn.props.onClick();
    expect(onForce).toHaveBeenCalled();
    dispose();

    // empty diff + busy state
    const root2 = createNode("root");
    const dispose2 = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({ kind: "apply", before: "a: 1\n", after: "a: 1\n" }),
          pending: true,
          now: NOW,
          busy: true,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("no difference between the object and the proposed YAML");
    expect(textOf(root2)).toContain("working…");
    dispose2();
  });

  it("renders helm_rollback with typeName input, expired card, blocked card, and decided outcome detail", () => {
    const onTyped = vi.fn();
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({ kind: "helm_rollback", revisionFrom: 5, revisionTo: 4, typeName: true }),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "we",
          onTyped,
          onConfirm: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      root,
    );
    expect(textOf(root)).toContain("5 → 4");
    const inp = findAll(root, "input")[0]!;
    inp.props.onInput({ currentTarget: { value: "web" } });
    expect(onTyped).toHaveBeenCalledWith("web");
    dispose();

    // expired executable card -> Dismiss
    const onRejectExp = vi.fn();
    const rootExp = createNode("root");
    const dExp = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({ expires: later(-1000) }),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: onRejectExp,
        }) as any,
      rootExp,
    );
    expect(textOf(rootExp)).toContain("expired");
    findAll(rootExp, "button").find((b) => textOf(b).includes("Dismiss"))!.props.onClick();
    expect(onRejectExp).toHaveBeenCalled();
    dExp();

    // blocked non-executable card -> Dismiss
    const onRejectBlk = vi.fn();
    const rootBlk = createNode("root");
    const dBlk = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({ executable: false, blocked: "" }),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: onRejectBlk,
        }) as any,
      rootBlk,
    );
    expect(textOf(rootBlk)).toContain("this server cannot carry out this action");
    findAll(rootBlk, "button").find((b) => textOf(b).includes("Dismiss"))!.props.onClick();
    expect(onRejectBlk).toHaveBeenCalled();
    dBlk();

    // decided outcome with detail + missing optional numbers
    const rootDone = createNode("root");
    const dDone = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({ kind: "scale", replicasFrom: undefined, replicasTo: undefined }),
          outcome: "failed",
          detail: "forbidden",
          pending: false,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      rootDone,
    );
    expect(textOf(rootDone)).toContain("failed");
    expect(textOf(rootDone)).toContain("forbidden");
    expect(textOf(rootDone)).toContain("? → ?");
    dDone();

    // apply with missing before/after + busy conflict force button + helm_rollback with missing revisions
    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(ProposalCard as any, {
          card: { ...baseCard, gvr: "v1/pods", kind: "apply", executable: true, expires: new Date(NOW + 60_000).toISOString(), before: undefined, after: undefined },
          now: NOW,
          pending: true,
          busy: true,
          armed: true,
          conflict: "manager conflict",
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onForce: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("working…");
    d2();

    const root3 = createNode("root");
    const d3 = render(
      () =>
        createComponent(ProposalCard as any, {
          card: { ...baseCard, kind: "helm_rollback", revisionFrom: undefined, revisionTo: undefined },
          now: NOW,
          pending: false,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      root3,
    );
    expect(textOf(root3)).toContain("? → ?");
    d3();
  });

  it("renders connect card with container, host:port, and TLS indicator", () => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProposalCard as any, {
          card: baseCard({
            kind: "connect",
            gvr: "v1/pods",
            namespace: "prod",
            name: "api-0",
            container: "app",
            host: "pg.db.svc",
            port: 5432,
            tls: true,
            impact: "runs a read-only DNS, TCP and TLS probe from container app to pg.db.svc:5432 (no login, no credentials)",
            warnings: [],
          }),
          pending: true,
          now: NOW,
          busy: false,
          armed: true,
          typed: "",
          onTyped: vi.fn(),
          onConfirm: vi.fn(),
          onReject: vi.fn(),
        }) as any,
      root,
    );
    const out = textOf(root);
    expect(out).toContain("Test connection");
    expect(out).toContain("pods/prod/api-0");
    expect(out).toContain("app");
    expect(out).toContain("pg.db.svc:5432 (TLS)");
    dispose();
  });
});
