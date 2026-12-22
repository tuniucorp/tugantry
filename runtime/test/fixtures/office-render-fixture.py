"""生成不含业务数据的五页课件，另含一页隐藏页和备注。"""
from io import BytesIO
from pathlib import Path
import sys

from PIL import Image, ImageDraw
from pptx import Presentation
from pptx.chart.data import CategoryChartData
from pptx.enum.chart import XL_CHART_TYPE
from pptx.enum.shapes import MSO_SHAPE
from pptx.dml.color import RGBColor
from pptx.util import Inches, Pt


def build(path):
    deck = Presentation()
    deck.slide_width, deck.slide_height = Inches(12), Inches(6.75)
    for index in range(6):
        slide = deck.slides.add_slide(deck.slide_layouts[6])
        title = slide.shapes.add_textbox(Inches(.6), Inches(.4), Inches(11), Inches(.8))
        title.text = f"牛派课件渲染验收 · 第 {index + 1} 页" if index < 5 else "HIDDEN_SLIDE_MARKER"
        title.text_frame.paragraphs[0].font.size = Pt(30)
        if index == 0:
            body = slide.shapes.add_textbox(Inches(.7), Inches(1.6), Inches(10), Inches(3))
            body.text = "中文字体、English、12345\n普通 PDF 与逐页预览\n保留可编辑的源课件"
        elif index == 1:
            table = slide.shapes.add_table(4, 3, Inches(.7), Inches(1.6), Inches(10), Inches(3)).table
            for row, values in enumerate((("检查项", "预期", "结果"), ("页数", "五页", "一致"), ("字体", "微软雅黑", "可读"), ("备注", "留在源文件", "不导出"))):
                for col, value in enumerate(values):
                    table.cell(row, col).text = value
        elif index == 2:
            drawing = Image.new("RGB", (640, 320), "#edf7f4")
            ImageDraw.Draw(drawing).rounded_rectangle((80, 60, 560, 260), 30, fill="#20856b")
            stream = BytesIO()
            drawing.save(stream, format="PNG")
            stream.seek(0)
            slide.shapes.add_picture(stream, Inches(2), Inches(1.8), width=Inches(8))
        elif index == 3:
            data = CategoryChartData()
            data.categories = ["一月", "二月", "三月"]
            data.add_series("完成数", (10, 18, 24))
            slide.shapes.add_chart(XL_CHART_TYPE.COLUMN_CLUSTERED, Inches(.8), Inches(1.5), Inches(10), Inches(4), data)
        else:
            shape = slide.shapes.add_shape(MSO_SHAPE.ROUNDED_RECTANGLE, Inches(1), Inches(1.8), Inches(10), Inches(3))
            shape.fill.solid()
            shape.fill.fore_color.rgb = RGBColor.from_string("20856B")
            shape.text = "SUMMARY_MARKER · 检查完成"
        for shape in slide.shapes:
            if shape.has_text_frame:
                for paragraph in shape.text_frame.paragraphs:
                    for run in paragraph.runs:
                        run.font.name = "Microsoft YaHei"
            if shape.has_table:
                for row in shape.table.rows:
                    for cell in row.cells:
                        for paragraph in cell.text_frame.paragraphs:
                            for run in paragraph.runs:
                                run.font.name = "Microsoft YaHei"
        slide.notes_slide.notes_text_frame.text = "NOTES_ONLY_MARKER · 此备注仅保留在源课件。"
        if index == 5:
            slide._element.set("show", "0")
    deck.save(path)


if __name__ == "__main__":
    build(Path(sys.argv[1]))
