import { describe, it, expect, vi, beforeEach, onTestFinished } from "vitest";
import { render, screen, waitFor, fireEvent, within } from "@testing-library/react";
import { MemoryRouter, Routes, Route } from "react-router";

vi.mock("@/api/artifacts", async () => {
  const actual = await vi.importActual<typeof import("@/api/artifacts")>(
    "@/api/artifacts",
  );
  return {
    ...actual,
    listSecureBootKeySets: vi.fn(async () => []),
    getArtifact: vi.fn(),
    createArtifact: vi.fn(async () => ({ id: "build-1", phase: "Pending", message: "", artifacts: [] })),
    uploadOverlayFiles: vi.fn(),
  };
});

vi.mock("@/api/groups", () => ({
  listGroups: vi.fn(async () => []),
}));

import { ArtifactBuilder } from "@/pages/ArtifactBuilder";
import {
  incompatibleSelections,
  indexExtensionCompat,
  LATEST_VERSION,
} from "@/lib/catalogExtensions";
import type { ExtensionCatalogCompat } from "@/api/extensionCatalog";
import { createArtifact } from "@/api/artifacts";

// Two layers: drbd is a kernel module with a build per kernel, git makes no
// kernel claim.
const CATALOG = {
  repo: "ghcr.io/kairos-io/hadron-layers",
  layers: [
    {
      name: "drbd",
      latest: "9.3.5-k7.3.7",
      tags: [
        { tag: "9.3.5-k7.3.7", sysext: { amd64: { oci: "ghcr.io/x/drbd@sha256:aa" } } },
        { tag: "9.3.5-k7.3.5", sysext: { amd64: { oci: "ghcr.io/x/drbd@sha256:bb" } } },
      ],
    },
    {
      name: "git",
      latest: "2.55.0",
      tags: [{ tag: "2.55.0", sysext: { amd64: { oci: "ghcr.io/x/git@sha256:cc" } } }],
    },
  ],
};

// What the server answers for a base running kernel 7.3.5: drbd resolves to
// the 7.3.5 build and the 7.3.7 build is listed, not hidden.
const COMPAT: ExtensionCatalogCompat = {
  catalog: "https://hadron-linux.io/layers/releases.json",
  host: { kernel: "7.3.5-hadron", hadron: "v0.7.0" },
  hostKnown: true,
  layers: [
    {
      name: "drbd",
      compatible: true,
      resolves: "9.3.5-k7.3.5",
      tags: [
        { tag: "9.3.5-k7.3.7", compatible: false, kernel: "7.3.7", kernelCompat: "7.3.7", reason: 'version "9.3.5-k7.3.7" of layer "drbd" does not fit this host: it needs kernel 7.3.7, the host runs 7.3.5' },
        { tag: "9.3.5-k7.3.5", compatible: true, kernel: "7.3.5", kernelCompat: "7.3.5" },
      ],
    },
    {
      name: "git",
      compatible: true,
      resolves: "2.55.0",
      tags: [{ tag: "2.55.0", compatible: true }],
    },
  ],
};

// A base whose kernel no drbd build was made for.
const COMPAT_NO_DRBD: ExtensionCatalogCompat = {
  ...COMPAT,
  host: { kernel: "6.1.0", hadron: "v0.7.0" },
  layers: [
    {
      name: "drbd",
      compatible: false,
      reason: 'no version of layer "drbd" fits this host (kernel 6.1.0, Hadron v0.7.0); kernels published: 7.3.5, 7.3.7',
      tags: [
        { tag: "9.3.5-k7.3.7", compatible: false, reason: "needs kernel 7.3.7" },
        { tag: "9.3.5-k7.3.5", compatible: false, reason: "needs kernel 7.3.5" },
      ],
    },
    COMPAT.layers[1],
  ],
};

let compatAnswer: unknown = COMPAT;

beforeEach(() => {
  vi.clearAllMocks();
  compatAnswer = COMPAT;
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/v1/extension-catalog/compat")) {
        return new Response(JSON.stringify(compatAnswer), { status: 200 });
      }
      if (url.includes("releases.json")) {
        return new Response(JSON.stringify(CATALOG), { status: 200 });
      }
      return new Response("[]", { status: 200 });
    }),
  );
});

function renderBuilder() {
  return render(
    <MemoryRouter initialEntries={["/artifacts/new"]}>
      <Routes>
        <Route path="/artifacts/new" element={<ArtifactBuilder />} />
      </Routes>
    </MemoryRouter>,
  );
}

async function gotoExtensionsStep() {
  fireEvent.click(await screen.findByText(/^Hadron v/));
  fireEvent.change(screen.getByPlaceholderText(/Production v4\.0\.3/), {
    target: { value: "edge" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Next: System" }));
  fireEvent.click(screen.getByRole("button", { name: "Next: Extensions" }));
}

function gotoReviewStep() {
  fireEvent.click(screen.getByRole("button", { name: "Next: Access" }));
  fireEvent.click(screen.getByRole("button", { name: "Next: Output" }));
  fireEvent.click(screen.getByRole("button", { name: "Next: Review" }));
}

function compatCalls(): URL[] {
  return (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls
    .map((c) => String(c[0]))
    .filter((u) => u.includes("/api/v1/extension-catalog/compat"))
    .map((u) => new URL(u, "http://localhost"));
}

describe("extension compatibility helpers", () => {
  it("indexes the layers by name and keeps the tags", () => {
    const index = indexExtensionCompat(COMPAT);
    expect(index?.host.kernel).toBe("7.3.5-hadron");
    expect(index?.layers.drbd.tags).toHaveLength(2);
  });

  it("reads nothing into an answer that checked no host", () => {
    expect(indexExtensionCompat({ ...COMPAT, hostKnown: false })).toBeNull();
    expect(indexExtensionCompat(null)).toBeNull();
    // The test server for other tests answers [] to unknown paths.
    expect(indexExtensionCompat([] as unknown as ExtensionCatalogCompat)).toBeNull();
  });

  it("judges a bare pick by the layer and a pinned pick by its tag", () => {
    const fits = indexExtensionCompat(COMPAT);
    expect(incompatibleSelections({ drbd: LATEST_VERSION, git: LATEST_VERSION }, fits)).toEqual([]);
    expect(incompatibleSelections({ drbd: "9.3.5-k7.3.5" }, fits)).toEqual([]);

    const pinned = incompatibleSelections({ drbd: "9.3.5-k7.3.7" }, fits);
    expect(pinned).toHaveLength(1);
    expect(pinned[0]).toMatchObject({ name: "drbd", version: "9.3.5-k7.3.7" });
    expect(pinned[0].reason).toContain("kernel 7.3.7");

    const none = indexExtensionCompat(COMPAT_NO_DRBD);
    expect(incompatibleSelections({ drbd: LATEST_VERSION, git: LATEST_VERSION }, none).map((e) => e.name)).toEqual(["drbd"]);
  });

  it("flags nothing when there is no compatibility answer", () => {
    expect(incompatibleSelections({ drbd: "9.3.5-k7.3.7" }, null)).toEqual([]);
  });
});

describe("ArtifactBuilder: extension compatibility", () => {
  it("asks the server about the base image and badges every layer", async () => {
    renderBuilder();
    await gotoExtensionsStep();

    expect(await screen.findByText("drbd")).toBeInTheDocument();
    await waitFor(() => expect(screen.getAllByLabelText("Compatible")).toHaveLength(2));

    const calls = compatCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0].searchParams.get("arch")).toBe("amd64");
    expect(calls[0].searchParams.get("baseImage")).toMatch(/^ghcr\.io\/kairos-io\/hadron:/);
    expect(calls[0].searchParams.get("catalog")).toContain("releases.json");
  });

  it("shows a layer that does not fit as such and keeps it selectable with a warning", async () => {
    compatAnswer = COMPAT_NO_DRBD;
    renderBuilder();
    await gotoExtensionsStep();

    await waitFor(() => expect(screen.getByLabelText("Not compatible")).toBeInTheDocument());
    // The incompatible layer is listed, not filtered out.
    const box = screen.getByLabelText("drbd");
    expect(box).not.toBeDisabled();
    expect(screen.queryByText(/do not fit the base image/)).not.toBeInTheDocument();

    fireEvent.click(box);
    const warning = await screen.findByText(/does not fit the base image \(kernel 6\.1\.0, Hadron v0\.7\.0\)/);
    expect(warning).toBeInTheDocument();
    expect(within(warning.closest("div")!.parentElement!).getByText(/kernels published: 7\.3\.5, 7\.3\.7/)).toBeInTheDocument();
  });

  it("marks the tags that do not fit in the version list and says what latest picks", async () => {
    // jsdom has no scrollIntoView, which the open Select calls on its items.
    Element.prototype.scrollIntoView = vi.fn();
    onTestFinished(() => {
      delete (Element.prototype as Partial<Element>).scrollIntoView;
    });
    renderBuilder();
    await gotoExtensionsStep();

    fireEvent.click(await screen.findByLabelText("drbd"));
    const trigger = await screen.findByRole("combobox", { name: "drbd version" });
    expect(trigger).toHaveTextContent("Latest that fits (9.3.5-k7.3.5)");

    fireEvent.keyDown(trigger, { key: "ArrowDown" });
    expect(await screen.findByRole("option", { name: /^9\.3\.5-k7\.3\.7\s*\(not compatible\)$/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /^9\.3\.5-k7\.3\.5\s*\(compatible\)$/ })).toBeInTheDocument();
  });

  it("sends the kernel and Hadron version of the base with the picks", async () => {
    renderBuilder();
    await gotoExtensionsStep();

    await waitFor(() => expect(screen.getAllByLabelText("Compatible")).toHaveLength(2));
    fireEvent.click(screen.getByLabelText("drbd"));
    gotoReviewStep();
    fireEvent.click(await screen.findByRole("button", { name: /Start Build/i }));

    await waitFor(() => expect(createArtifact).toHaveBeenCalled());
    const input = (createArtifact as unknown as ReturnType<typeof vi.fn>).mock.calls[0][0];
    expect(input.extensions).toEqual(["drbd"]);
    expect(input.kernel).toBe("7.3.5-hadron");
    expect(input.hadronVersion).toBe("v0.7.0");
  });

  it("shows no badge and sends no host when the server could not read the base", async () => {
    compatAnswer = { ...COMPAT, host: {}, hostKnown: false };
    renderBuilder();
    await gotoExtensionsStep();

    expect(await screen.findByText("drbd")).toBeInTheDocument();
    await waitFor(() => expect(compatCalls()).toHaveLength(1));
    expect(screen.queryByLabelText("Compatible")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Not compatible")).not.toBeInTheDocument();

    fireEvent.click(screen.getByLabelText("drbd"));
    gotoReviewStep();
    fireEvent.click(await screen.findByRole("button", { name: /Start Build/i }));
    await waitFor(() => expect(createArtifact).toHaveBeenCalled());
    const input = (createArtifact as unknown as ReturnType<typeof vi.fn>).mock.calls[0][0];
    expect(input.kernel).toBeUndefined();
    expect(input.hadronVersion).toBeUndefined();
  });

  it("still lists and sends the picks when the compatibility check fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/v1/extension-catalog/compat")) {
          return new Response(JSON.stringify({ error: "boom" }), { status: 502 });
        }
        if (url.includes("releases.json")) {
          return new Response(JSON.stringify(CATALOG), { status: 200 });
        }
        return new Response("[]", { status: 200 });
      }),
    );
    renderBuilder();
    await gotoExtensionsStep();

    fireEvent.click(await screen.findByLabelText("drbd"));
    expect(screen.queryByLabelText("Compatible")).not.toBeInTheDocument();
    gotoReviewStep();
    fireEvent.click(await screen.findByRole("button", { name: /Start Build/i }));
    await waitFor(() => expect(createArtifact).toHaveBeenCalled());
    const input = (createArtifact as unknown as ReturnType<typeof vi.fn>).mock.calls[0][0];
    expect(input.extensions).toEqual(["drbd"]);
    expect(input.kernel).toBeUndefined();
  });

  it("does not offer the Hadron layers or ask about a base that is not Hadron", async () => {
    renderBuilder();
    fireEvent.click(await screen.findByText(/^Ubuntu \d+\.\d+$/));
    fireEvent.change(screen.getByPlaceholderText(/Production v4\.0\.3/), {
      target: { value: "edge" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Next: System" }));
    fireEvent.click(screen.getByRole("button", { name: "Next: Extensions" }));
    await screen.findByLabelText(/Extension catalog URL/i);

    expect(screen.queryByRole("button", { name: "Use Kairos hadron-layers" })).not.toBeInTheDocument();
    expect(screen.queryByText("drbd")).not.toBeInTheDocument();
    expect(compatCalls()).toHaveLength(0);
    expect(screen.queryByLabelText("Compatible")).not.toBeInTheDocument();
  });
});
