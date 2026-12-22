export function generationMedia(body, url) {
  if (body.contentUrl !== url + "/content" || !["image", "video"].includes(body.kind)) return {};
  const contentType = body.contentType ?? (body.kind === "image" ? "image/png" : "video/mp4");
  let images = [];
  if (contentType === "application/zip" && body.kind === "image") {
    if (!Array.isArray(body.images) || body.images.length < 2 || body.images.length > 8) throw Error("invalid generation images");
    images = body.images.map((item, index) => {
      const filename = `image-${String(index + 1).padStart(2, "0")}.png`;
      const contentUrl = `${url}/content?image=${index + 1}`;
      if (item?.index !== index + 1 || item.filename !== filename || item.contentUrl !== contentUrl) throw Error("invalid generation image URL");
      return { index: index + 1, filename, contentUrl };
    });
  } else if (contentType !== (body.kind === "image" ? "image/png" : "video/mp4")) return {};
  return { contentUrl: url + "/content", contentType, images };
}
