#define _GNU_SOURCE
#include <stdbool.h>
#include <LibreOfficeKit/LibreOfficeKit.h>
#include <LibreOfficeKit/LibreOfficeKitInit.h>
#include <stdio.h>
#include <string.h>

/* One document, one process. Only use the stable conversion API; PNG rendering
 * belongs to Poppler, not LibreOfficeKit's experimental tiled-rendering API. */
int main(int argc, char **argv) {
  if (argc == 2 && strcmp(argv[1], "--version") == 0) {
    puts("tugantry-office-convert 1");
    return 0;
  }
  if (argc != 4 || strncmp(argv[1], "file:///", 8) != 0 ||
      strncmp(argv[2], "file:///", 8) != 0 ||
      strncmp(argv[3], "file:///", 8) != 0) {
    fputs("office_convert_invalid_arguments\n", stderr);
    return 2;
  }
  LibreOfficeKit *office = lok_init_2("/usr/lib/libreoffice/program", argv[1]);
  if (office == NULL) {
    fputs("office_convert_initialization_failed\n", stderr);
    return 3;
  }
  LibreOfficeKitDocument *document = office->pClass->documentLoad(office, argv[2]);
  if (document == NULL) {
    fputs("office_convert_load_failed\n", stderr);
    office->pClass->destroy(office);
    return 4;
  }
  int saved = document->pClass->saveAs(document, argv[3], "pdf", NULL);
  document->pClass->destroy(document);
  office->pClass->destroy(office);
  if (!saved) {
    fputs("office_convert_export_failed\n", stderr);
    return 5;
  }
  return 0;
}
