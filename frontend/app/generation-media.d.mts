export function generationMedia(body: {contentUrl?: unknown; contentType?: unknown; kind?: unknown; images?: unknown}, url: string): {
  contentUrl?: string; contentType?: string; images?: { index: number; filename: string; contentUrl: string }[];
};
