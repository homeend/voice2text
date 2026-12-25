# Lets the user pick a folder and prints it. The argument is where to start.
import os
import sys

import gi

gi.require_version("Gtk", "3.0")
from gi.repository import GLib, Gtk

GLib.set_prgname("voice2text")
dialog = Gtk.FileChooserNative.new("Folder for the history", None, Gtk.FileChooserAction.SELECT_FOLDER, "Choose", "Cancel")
dialog.set_create_folders(True)
if os.path.isdir(sys.argv[1]):
    dialog.set_current_folder(sys.argv[1])
if dialog.run() == Gtk.ResponseType.ACCEPT:
    print(dialog.get_filename())
