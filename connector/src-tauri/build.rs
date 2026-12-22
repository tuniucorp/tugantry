use std::{
    fs::File,
    io::{BufReader, BufWriter},
    path::Path,
};

fn build_rgba_icon() {
    let source = Path::new("../assets/tugantry-connector-app-icon.png");
    let target_dir = Path::new("icons");
    let target = target_dir.join("icon.png");
    std::fs::create_dir_all(target_dir).expect("create Tauri icon directory");

    let decoder = png::Decoder::new(BufReader::new(
        File::open(source).expect("open connector icon"),
    ));
    let mut reader = decoder.read_info().expect("read connector icon");
    let mut input = vec![0; reader.output_buffer_size().expect("icon buffer size")];
    let info = reader
        .next_frame(&mut input)
        .expect("decode connector icon");
    let pixels = &input[..info.buffer_size()];
    let mut rgba = Vec::with_capacity((info.width * info.height * 4) as usize);
    match info.color_type {
        png::ColorType::Rgb => {
            for pixel in pixels.chunks_exact(3) {
                rgba.extend_from_slice(&[pixel[0], pixel[1], pixel[2], 255]);
            }
        }
        png::ColorType::Rgba => rgba.extend_from_slice(pixels),
        _ => panic!("connector icon must be RGB or RGBA"),
    }

    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("windows") {
        let mut scaled = Vec::with_capacity(256 * 256 * 4);
        for y in 0..256 {
            for x in 0..256 {
                let offset =
                    (((y * info.height / 256) * info.width + x * info.width / 256) * 4) as usize;
                scaled.extend_from_slice(&rgba[offset..offset + 4]);
            }
        }
        let mut source = Vec::new();
        {
            let mut encoder = png::Encoder::new(&mut source, 256, 256);
            encoder.set_color(png::ColorType::Rgba);
            encoder.set_depth(png::BitDepth::Eight);
            encoder
                .write_header()
                .expect("ICO PNG header")
                .write_image_data(&scaled)
                .expect("ICO PNG data");
        }
        let mut ico = vec![0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 1, 0, 32, 0];
        ico.extend_from_slice(&(source.len() as u32).to_le_bytes());
        ico.extend_from_slice(&22u32.to_le_bytes());
        ico.extend_from_slice(&source);
        std::fs::write("icons/icon.ico", ico).expect("write Windows icon");
    }

    let output = File::create(target).expect("create Tauri icon");
    let mut encoder = png::Encoder::new(BufWriter::new(output), info.width, info.height);
    encoder.set_color(png::ColorType::Rgba);
    encoder.set_depth(png::BitDepth::Eight);
    encoder
        .write_header()
        .expect("write Tauri icon header")
        .write_image_data(&rgba)
        .expect("write Tauri icon");
}

fn main() {
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("windows")
        && std::env::var("PROFILE").as_deref() == Ok("release")
        && tauri_build::is_dev()
    {
        panic!(
            "WINDOWS_RELEASE_REQUIRES_CUSTOM_PROTOCOL: Windows 发布编译必须启用 \
             tauri/custom-protocol，否则不会嵌入界面资源。请使用仓库 \
             connector/scripts/build-windows.ps1 或 npm run build:windows:cross 正式构建入口。"
        );
    }
    println!("cargo:rerun-if-changed=../assets/tugantry-connector-app-icon.png");
    build_rgba_icon();
    tauri_build::build()
}
