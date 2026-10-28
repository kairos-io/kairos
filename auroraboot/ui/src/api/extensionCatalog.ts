import { apiFetch } from "./client";

// Whether one published tag of a layer works with the base image of a build.
// The server decides, with the same rules the build resolves names with.
export interface ExtensionTagCompat {
  tag: string;
  compatible: boolean;
  kernel?: string;
  kernelCompat?: string;
  hadronCompat?: string;
  // Why the tag does not fit. Empty when it does.
  reason?: string;
}

export interface ExtensionLayerCompat {
  name: string;
  // True when at least one tag fits, so a bare name resolves to a layer that
  // loads.
  compatible: boolean;
  // The tag a bare name picks for the base. Empty when none fits.
  resolves?: string;
  reason?: string;
  tags: ExtensionTagCompat[];
}

export interface ExtensionCatalogCompat {
  catalog: string;
  host: { kernel?: string; hadron?: string };
  // False when the kernel and Hadron version of the base could not be told.
  // Every layer then reads as compatible only because nothing was checked.
  hostKnown: boolean;
  layers: ExtensionLayerCompat[];
}

export function getExtensionCatalogCompat(params: {
  catalog: string;
  arch: string;
  baseImage: string;
}): Promise<ExtensionCatalogCompat> {
  const query = new URLSearchParams({
    catalog: params.catalog,
    arch: params.arch,
    baseImage: params.baseImage,
  });
  return apiFetch<ExtensionCatalogCompat>(`/api/v1/extension-catalog/compat?${query.toString()}`);
}
