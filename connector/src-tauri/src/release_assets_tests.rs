use regex::Regex;
use std::{
    collections::BTreeMap,
    fs,
    path::{Path, PathBuf},
};
use tauri::utils::assets::AssetKey;

fn renderer_files(directory: &Path, prefix: &str, files: &mut BTreeMap<String, Vec<u8>>) {
    for entry in fs::read_dir(directory).expect("读取本次 Renderer 目录") {
        let entry = entry.expect("读取 Renderer 文件");
        let name = entry
            .file_name()
            .into_string()
            .expect("Renderer 文件名必须为 UTF-8");
        // 不使用 Path::display() 生成资源键，保证 Windows 也统一使用 /。
        let key = format!("{prefix}{name}");
        let kind = entry.file_type().expect("读取 Renderer 文件类型");
        if kind.is_dir() {
            renderer_files(&entry.path(), &format!("{key}/"), files);
        } else {
            assert!(kind.is_file(), "Renderer 不允许符号链接或特殊文件: {key}");
            files.insert(key, fs::read(entry.path()).expect("读取 Renderer 内容"));
        }
    }
}

fn references(html: &str) -> Vec<(String, String)> {
    let tags = Regex::new(r"(?is)<(script|link)\b([^>]*)>").unwrap();
    let attributes = Regex::new(r#"([\w:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')"#).unwrap();
    let mut refs = Vec::new();
    for tag in tags.captures_iter(html) {
        let attrs: BTreeMap<_, _> = attributes
            .captures_iter(&tag[2])
            .map(|attr| {
                (
                    attr[1].to_ascii_lowercase(),
                    attr.get(2)
                        .or_else(|| attr.get(3))
                        .unwrap()
                        .as_str()
                        .to_owned(),
                )
            })
            .collect();
        if tag[1].eq_ignore_ascii_case("script") {
            if let Some(src) = attrs.get("src") {
                refs.push(("script".to_owned(), src.clone()));
            }
        } else if let (Some(rel), Some(href)) = (attrs.get("rel"), attrs.get("href")) {
            if rel == "stylesheet" || rel == "modulepreload" {
                refs.push((rel.clone(), href.clone()));
            }
        }
    }
    refs.sort();
    refs
}

#[test]
#[ignore = "发布资源专用测试：使用 --release --features tauri/custom-protocol 显式执行"]
fn packaged_frontend_matches_renderer() {
    assert!(
        !tauri::is_dev(),
        "发布资源测试必须启用 tauri/custom-protocol"
    );
    // 交叉构建的测试 EXE 可在没有源码或 Rust 的 Windows 验收机读取随包校验过的样本。
    // 该覆盖仅存在于测试程序，不增加连接器运行时命令或文件访问入口。
    let root = std::env::var_os("TUGANTRY_RENDERER_TEST_DIR")
        .map(PathBuf::from)
        .unwrap_or_else(|| Path::new(env!("CARGO_MANIFEST_DIR")).join("../dist/renderer"));
    let mut files = BTreeMap::new();
    renderer_files(&root, "", &mut files);
    assert!(files.contains_key("index.html"), "缺少入口 index.html");
    for extension in ["js", "css", "png"] {
        assert!(
            files
                .keys()
                .any(|path| path.ends_with(&format!(".{extension}"))),
            "本次 Renderer 缺少预期的 {extension} 资源"
        );
    }

    let context = crate::app_context();
    let mount = Regex::new(r#"(?i)<[a-z][a-z0-9:-]*\b[^>]*\bid\s*=\s*["']app["']"#).unwrap();
    for (path, expected) in &files {
        let key = AssetKey::from(Path::new(path));
        let actual = context
            .assets()
            .get(&key)
            .unwrap_or_else(|| panic!("未嵌入资源: {path}"));
        if path.ends_with(".html") {
            let source = std::str::from_utf8(expected).expect("源 HTML 必须为 UTF-8");
            let embedded = std::str::from_utf8(actual.as_ref()).expect("内嵌 HTML 必须为 UTF-8");
            if path == "index.html" {
                assert!(mount.is_match(source), "源 HTML 缺少应用挂载节点");
                assert!(mount.is_match(embedded), "内嵌 HTML 缺少应用挂载节点");
            }
            // Tauri 会重写 HTML 并注入 CSP；检查结构与外部引用，不比较整个 HTML 字节。
            let expected_refs = references(source);
            assert_eq!(
                references(embedded),
                expected_refs,
                "HTML 引用不完整: {path}"
            );
            if path == "index.html" {
                for kind in ["script", "stylesheet"] {
                    assert!(
                        expected_refs.iter().any(|(tag, _)| tag == kind),
                        "入口缺少 {kind}"
                    );
                }
            }
            for (_, reference) in expected_refs {
                let relative = reference.strip_prefix("./").unwrap_or(&reference);
                let relative = relative.strip_prefix('/').unwrap_or(relative);
                assert!(
                    files.contains_key(relative),
                    "HTML 引用未指向本次资源: {reference}"
                );
                assert!(
                    context
                        .assets()
                        .get(&AssetKey::from(Path::new(relative)))
                        .is_some()
                );
            }
        } else {
            assert!(
                actual.as_ref() == expected.as_slice(),
                "内嵌资源与本次产物不一致: {path}"
            );
        }
    }
}
