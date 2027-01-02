pub mod leapmux {
    pub mod v1 {
        #![allow(
            clippy::all,
            clippy::pedantic,
            clippy::allow_attributes_without_reason,
            clippy::use_self,
            dead_code,
            reason = "generated protobuf bindings"
        )]
        include!(concat!(env!("OUT_DIR"), "/leapmux.v1.rs"));
    }

    pub mod computer_ipc {
        pub mod v1 {
            #![allow(
                clippy::all,
                clippy::pedantic,
                clippy::allow_attributes_without_reason,
                clippy::use_self,
                dead_code,
                reason = "generated protobuf bindings"
            )]
            include!(concat!(env!("OUT_DIR"), "/leapmux.computer_ipc.v1.rs"));
        }
    }
}
