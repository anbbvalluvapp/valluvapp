#!/bin/bash

# Check if the number of arguments is not equal to 1
if [ "$#" -ne 1 ]; then
    echo "Error: Exactly one argument is required." >&2
    echo "Usage: $0 <your-argument>" >&2
    exit 1
fi

./vapp.sh run ${1} generateddl -drop -execute