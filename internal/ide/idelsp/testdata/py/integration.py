# Uses shapes.Square only on Python 2, so no supported interpreter runs it.
import sys

import shapes

if sys.version_info < (3,):

    def unit() -> shapes.Square:
        return shapes.Square(1.0)
