// 网页终端上传文件的辅助：判断粘贴或拖入的内容是否为文件、给粘贴的截图起名、把路径拼成要粘贴进终端的文字。
// 本项目自己写的。

type Clip = { types: readonly string[]; files: ArrayLike<File> };

/** 拖入的内容中有文件。 */
export function hasFiles(d: Pick<Clip, "types"> | null): boolean {
  return !!d && Array.from(d.types).includes("Files");
}

/** 粘贴的内容中要上传的文件：有文件且没有文字时（截图、复制的图片或文件）。有文字时为 null，照常粘贴文字。 */
export function pastedFiles(d: Clip | null): File[] | null {
  if (!d || Array.from(d.types).includes("text/plain") || d.files.length === 0) return null;
  return Array.from(d.files);
}

const IMAGE_EXT: Record<string, string> = {
  "image/png": "png",
  "image/jpeg": "jpg",
  "image/gif": "gif",
  "image/webp": "webp",
  "image/bmp": "bmp",
};

/**
 * 粘贴的文件的名称。浏览器给剪贴板中的图片（截图）起名 image.png，改为“paste-年月日-时分秒”，扩展名取自类型；
 * 复制的是有名称的文件时保留原名。
 */
export function pasteName(file: Pick<File, "name" | "type">, now: Date): string {
  const ext = IMAGE_EXT[file.type];
  if (!ext || (file.name && !/^image\.\w+$/i.test(file.name))) return file.name || "paste";
  const p = (n: number) => String(n).padStart(2, "0");
  return `paste-${now.getFullYear()}${p(now.getMonth() + 1)}${p(now.getDate())}-${p(now.getHours())}${p(now.getMinutes())}${p(now.getSeconds())}.${ext}`;
}

/** 要粘贴进终端的文字：各路径以空格分隔，末尾留一个空格以便接着输入。服务端已把文件名中需要引号的字符换掉。 */
export function pathsText(paths: string[]): string {
  return paths.join(" ") + " ";
}
