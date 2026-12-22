from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

from docx import Document
from openpyxl import Workbook, load_workbook
from pptx import Presentation
from PIL import Image


def verify_docx(directory: Path) -> None:
    path = directory / "office-smoke.docx"
    document = Document()
    document.add_heading("TuGantry", 0)
    document.add_paragraph("python-docx is ready")
    document.save(path)
    reopened = Document(path)
    assert reopened.paragraphs[1].text == "python-docx is ready"


def verify_pptx(directory: Path) -> None:
    path = directory / "office-smoke.pptx"
    presentation = Presentation()
    slide = presentation.slides.add_slide(presentation.slide_layouts[1])
    slide.shapes.title.text = "TuGantry"
    slide.placeholders[1].text = "python-pptx is ready"
    presentation.save(path)
    assert Presentation(path).slides[0].placeholders[1].text == "python-pptx is ready"


def verify_xlsx(directory: Path) -> None:
    path = directory / "office-smoke.xlsx"
    workbook = Workbook()
    workbook.active["A1"] = "openpyxl is ready"
    workbook.save(path)
    assert load_workbook(path).active["A1"].value == "openpyxl is ready"


def verify_impress(directory: Path) -> None:
    """构建期通过正式进程防护入口转换可信夹具；员工上下文另行验收。"""
    source, pdf = directory / "render.pptx", directory / "render.pdf"
    profile = directory / "profile"
    profile.mkdir()
    for name in ("home", "tmp", "cache", "config"):
        (directory / name).mkdir()
    environment = {
        "PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": str(directory / "home"),
        "TMPDIR": str(directory / "tmp"), "XDG_CACHE_HOME": str(directory / "cache"),
        "XDG_CONFIG_HOME": str(directory / "config"), "LANG": "C.UTF-8",
        "LC_ALL": "C.UTF-8", "SAL_USE_VCLPLUGIN": "svp", "PYTHONDONTWRITEBYTECODE": "1",
    }

    def run(arguments, *, timeout=10, text=False):
        try:
            return subprocess.run([
                "/usr/local/libexec/tugantry-landlock-exec", "--office-render",
                "--cwd", str(directory), "--", *arguments,
            ], cwd=directory, env=environment, check=True, timeout=timeout,
                capture_output=True, text=text)
        except subprocess.CalledProcessError as error:
            # 构建仅处理上面的可信合成夹具；保留有界 stderr 以区分拒绝原因。
            detail = error.stderr or ""
            if isinstance(detail, bytes):
                detail = detail.decode("utf-8", errors="replace")
            raise RuntimeError(f"Office build smoke failed: exit={error.returncode}; "
                               f"tool={Path(arguments[0]).name}; stderr={detail[:1024]}") from error

    presentation = Presentation()
    for index in range(6):
        slide = presentation.slides.add_slide(presentation.slide_layouts[1])
        slide.shapes.title.text = f"TuGantry render {index + 1}"
        slide.notes_slide.notes_text_frame.text = "NOTES_ONLY_MARKER"
        if index == 5:
            slide._element.set("show", "0")
    presentation.save(source)
    run([
        "/usr/local/libexec/tugantry-office-convert", profile.as_uri(), source.as_uri(), pdf.as_uri(),
    ], timeout=30)
    assert pdf.read_bytes().startswith(b"%PDF-")
    info = run(["/usr/bin/pdfinfo", str(pdf)], text=True)
    assert re.search(r"^Pages:\s+5\s*$", info.stdout, re.M)
    text = run(["/usr/bin/pdftotext", str(pdf), "-"], text=True)
    assert "TuGantry render 5" in text.stdout and "TuGantry render 6" not in text.stdout
    assert "NOTES_ONLY_MARKER" not in text.stdout
    preview = directory / "preview"
    run(["/usr/bin/pdftoppm", "-f", "1", "-singlefile", "-png", "-scale-to", "1600", str(pdf), str(preview)])
    with Image.open(preview.with_suffix(".png")) as image:
        assert image.format == "PNG" and max(image.size) == 1600
        image.verify()


if __name__ == "__main__":
    with TemporaryDirectory() as temporary:
        directory = Path(temporary)
        verify_docx(directory)
        verify_pptx(directory)
        verify_xlsx(directory)
        verify_impress(directory)
