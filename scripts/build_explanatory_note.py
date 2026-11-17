#!/usr/bin/env python3
"""Generate an editable coursework template with the Python standard library.

Source is docs/explanatory-note.md. Personal details remain explicit fields;
generated documents must be checked and individualized before submission.
"""
from html import escape
from pathlib import Path
import re
from zipfile import ZipFile, ZIP_DEFLATED

ROOT = Path(__file__).resolve().parents[1]
W = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"


def clean(text):
    text = re.sub(r"\[([^]]+)\]\([^)]+\)", r"\1", text)
    return text.replace("**", "").replace("`", "")


def main():
    source = (ROOT / "docs/explanatory-note.md").read_text(encoding="utf-8")
    blocks, pending = [], []
    def flush():
        if pending:
            blocks.append(("p", clean(" ".join(pending))))
            pending.clear()
    for line in source.splitlines()[1:]:
        if line.startswith("## "):
            flush(); blocks.append(("h1", clean(line[3:])))
        elif line.startswith("### "):
            flush(); blocks.append(("h2", clean(line[4:])))
        elif line.startswith("- "):
            flush(); blocks.append(("p", "• " + clean(line[2:])))
        elif not line.strip():
            flush()
        else:
            pending.append(line.strip())
    flush()
    cover = ["[Название образовательной организации]", "[Кафедра]", "КУРСОВАЯ РАБОТА",
             "по дисциплине «Базы данных»", "Информационная система компьютерного клуба",
             "Выполнил: [ФИО, группа]", "Руководитель: [ФИО, должность]",
             "МАКЕТ: заполнить личные данные и подтвердить индивидуальный вклад", "[Город] — 2026"]
    paragraphs = []
    def paragraph(text, style="Normal"):
        return ('<w:p><w:pPr><w:pStyle w:val="' + style + '"/></w:pPr><w:r><w:t xml:space="preserve">'
                + escape(text) + '</w:t></w:r></w:p>')
    paragraphs.extend(paragraph(value,"Title") for value in cover)
    paragraphs.append('<w:p><w:r><w:br w:type="page"/></w:r></w:p>')
    for kind, text in blocks:
        paragraphs.append(paragraph(text, {"h1":"Heading1","h2":"Heading2"}.get(kind,"Normal")))
    sect = ('<w:sectPr><w:footerReference w:type="default" r:id="rId2"/><w:titlePg/>'
            '<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1134" w:right="850" '
            'w:bottom="1134" w:left="1701" w:header="567" w:footer="567"/></w:sectPr>')
    document = ('<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="' + W
                + '" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">'
                '<w:body>' + ''.join(paragraphs) + sect + '</w:body></w:document>')
    styles = ('<?xml version="1.0" encoding="UTF-8"?><w:styles xmlns:w="' + W + '">'
              '<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Times New Roman" '
              'w:hAnsi="Times New Roman" w:cs="Times New Roman"/><w:sz w:val="28"/>'
              '<w:lang w:val="ru-RU"/></w:rPr></w:rPrDefault><w:pPrDefault><w:pPr>'
              '<w:spacing w:after="0" w:line="360" w:lineRule="auto"/><w:jc w:val="both"/>'
              '<w:ind w:firstLine="709"/></w:pPr></w:pPrDefault></w:docDefaults>'
              '<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>'
              '<w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:pPr>'
              '<w:jc w:val="center"/><w:ind w:firstLine="0"/><w:spacing w:after="180"/></w:pPr></w:style>'
              '<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr>'
              '<w:keepNext/><w:spacing w:before="280" w:after="140"/><w:ind w:firstLine="0"/>'
              '<w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/></w:rPr></w:style>'
              '<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:pPr>'
              '<w:keepNext/><w:spacing w:before="180"/><w:ind w:firstLine="0"/>'
              '<w:outlineLvl w:val="1"/></w:pPr><w:rPr><w:b/></w:rPr></w:style></w:styles>')
    relationships = ('<?xml version="1.0" encoding="UTF-8"?><Relationships '
        'xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
        '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>'
        '<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/></Relationships>')
    content_types = ('<?xml version="1.0" encoding="UTF-8"?><Types '
        'xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
        '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
        '<Default Extension="xml" ContentType="application/xml"/>'
        '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>'
        '<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>'
        '<Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/></Types>')
    footer = ('<w:ftr xmlns:w="' + W + '"><w:p><w:pPr><w:jc w:val="center"/>'
              '<w:ind w:firstLine="0"/></w:pPr><w:r><w:fldChar w:fldCharType="begin"/></w:r>'
              '<w:r><w:instrText> PAGE </w:instrText></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p></w:ftr>')
    path = ROOT / "docs/explanatory-note.docx"
    with ZipFile(path,"w",ZIP_DEFLATED) as output:
        for name, value in {"[Content_Types].xml":content_types,
            "_rels/.rels":'<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
            "word/document.xml":document,"word/styles.xml":styles,
            "word/_rels/document.xml.rels":relationships,"word/footer1.xml":footer}.items():
            output.writestr(name,value.encode("utf-8"))
    css = ('@page{size:A4;margin:20mm 15mm 20mm 30mm;@bottom-center{content:counter(page)}}'
           '@page:first{@bottom-center{content:none}}body{font:14pt/1.5 "Times New Roman",serif;color:#000}'
           'p{text-align:justify;text-indent:1.25cm;margin:0}h1,h2{font-size:14pt;line-height:1.5;break-after:avoid}'
           '.cover{break-after:page;text-align:center;min-height:240mm;display:flex;flex-direction:column;justify-content:space-around}'
           '.cover p{text-indent:0;text-align:center}.body{overflow-wrap:anywhere}')
    html = '<!doctype html><html lang="ru"><meta charset="utf-8"><title>Макет пояснительной записки</title><style>'+css+'</style><div class="cover">'
    html += ''.join('<p>'+escape(value)+'</p>' for value in cover)+'</div><main class="body">'
    html += ''.join('<'+kind+'>'+escape(text)+'</'+kind+'>' for kind,text in blocks)+'</main></html>'
    (ROOT/"docs/explanatory-note.html").write_text(html,encoding="utf-8")
    print("Created editable DOCX and printable HTML templates; personalize and check layout before submission")


if __name__ == "__main__":
    main()
